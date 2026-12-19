// Package executor applies a plan: it asks for confirmation when needed, runs the
// changes through a backend (in plan order, or several at a time when the graph allows it) and reports
// progress and partial failures.
package executor

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/diag"
	"github.com/ninilich/ucat/internal/planner"
	"github.com/ninilich/ucat/internal/term"
)

// ErrCancelled is returned when the confirmation prompt is declined or has no input.
var ErrCancelled = errors.New("apply cancelled")

// ErrConfirmRead is returned when reading the confirmation fails for a reason other than EOF.
// It is a failure, not a user refusal, so it is not ErrCancelled.
var ErrConfirmRead = errors.New("failed to read confirmation")

// ErrInterrupted is returned when the context was canceled (Ctrl+C, SIGTERM) before the plan was done:
// the step that was running has finished, the later ones were not started. It wraps context.Canceled.
var ErrInterrupted = fmt.Errorf("apply interrupted: %w", context.Canceled)

// ApplyError is the failure of one change: Change is the change the backend rejected, Err the reason
// (backend, SDK or UC error). Its text, `apply "<describe>": <reason>`, is the error field of the
// --json result; commands build their own text from the fields.
type ApplyError struct {
	Change change.Change
	Err    error
}

func (e *ApplyError) Error() string { return fmt.Sprintf("apply %q: %v", e.Change.Describe(), e.Err) }

// Unwrap returns the reason.
func (e *ApplyError) Unwrap() error { return e.Err }

// ExecOpts controls execution behavior.
type ExecOpts struct {
	AutoApprove bool
	// Now is the clock of the step durations; nil means time.Now. Tests inject their own. With Parallelism
	// above 1 it is called from several goroutines at once, so it must be safe for concurrent use.
	Now func() time.Time
	// Parallelism is the largest number of steps that run at the same time; a value below 1 counts as 1.
	// See Workers.
	Parallelism int
}

// Workers is the number of steps that run at the same time for the given Parallelism and number of
// steps: at least 1, at most steps.
func Workers(parallelism, steps int) int {
	return max(1, min(parallelism, steps))
}

// Failure is the change that stopped an apply: Step is its 1-based position in the plan (the i of
// the "[i/N]" lines), Change the change the backend rejected, Err the reason.
type Failure struct {
	Step   int
	Change change.Change
	Err    error
}

// The values of Result.Aborted: why an apply stopped before it ran everything.
const (
	AbortDeclined    = "declined"    // the prompt was answered with anything but yes, or had no input (EOF)
	AbortInputError  = "input_error" // reading the answer failed
	AbortInterrupted = "interrupted" // the context was canceled (Ctrl+C, SIGTERM): the running steps finished, the rest did not start
)

// Result is what an apply did, by plan step. AppliedSteps are the numbers of the steps that succeeded,
// Failures the steps that failed, and the Skipped steps never ran (or all of them, when the prompt was
// declined). Invariants: Total is the number of steps (a barrier node is not a step); Applied =
// len(AppliedSteps); both lists ascend by step number and do not overlap; Skipped = Total - Applied -
// len(Failures) in every outcome.
type Result struct {
	Total   int
	Applied int
	Skipped int
	// AppliedSteps are the 1-based numbers of the applied steps, ascending; nil when none was applied.
	AppliedSteps []int
	// Failures are the failed steps, ascending by Step; nil when none failed. The apply stops starting
	// steps at the first failure: with Parallelism 1 there is at most one failure, with more every step
	// that was running at that time and failed is listed.
	Failures []Failure
	// Aborted is AbortDeclined or AbortInputError when the confirmation stopped the apply before any
	// step ran (Skipped = Total, no failures), AbortInterrupted when the context was canceled before a
	// step could start; empty otherwise. An interrupted apply can have failures too (Parallelism above
	// 1: a step that was already running failed). A cancel that comes when no step is left to start,
	// or after a failure stopped the starts, is not an interruption.
	Aborted string
	// Elapsed is the time the steps took (from the first step to the last one that ran), by the Now
	// clock; the wait for the confirmation is not included. It is not part of the --json result.
	Elapsed time.Duration
}

// Execute applies plan as the graph planner.BuildGraph builds for it; see ExecuteGraph. It is a
// convenience wrapper used by tests: production code (cmd apply) calls ExecuteGraph with a graph it builds
// itself with planner.BuildGraph, so the graph and the executor are not hidden behind this call.
func Execute(ctx context.Context, plan []change.Change, b backend.UCBackend, opts ExecOpts, in io.Reader, out io.Writer) (Result, error) {
	return ExecuteGraph(ctx, planner.BuildGraph(plan), b, opts, in, out)
}

// ExecuteGraph applies the steps of g to the backend, always the ready node with the smallest index
// first (a node is ready when its dependencies are done). With one worker (see Workers) the steps run
// one by one in the order of the plan; with more, up to that many ready steps run at the same time and
// the lines of the steps are printed when they finish. If the plan contains destructive changes and
// AutoApprove is false, it prompts the user for confirmation. Fails fast on the first error: no new
// step starts, the running ones are finished, every failed change is reported on out as
// "[i/N] failed in <time>: ..." and returned in Result.Failures, the reason is not printed here.
// Returns the result by step and an error on failure or user decline; a declined prompt leaves every
// step skipped and Result.Failures empty. The error is the *ApplyError of the failure with the lowest
// step number if there is one, else ErrInterrupted if the run was interrupted, else nil.
//
// One goroutine, the caller's, owns the Result and out: the workers only call the backend and the clock
// and hand their outcome over a channel. A panic of a worker is recovered there and raised again in the
// caller's goroutine after the running steps are finished, as a *StepPanic that keeps the original value
// and the stack of the worker. With one worker the step runs in the caller's goroutine and its panic is not
// touched.
//
// The backend's ApplyChange and the clock opts.Now are called from several goroutines at the same time when
// there is more than one worker: both must be safe for concurrent use.
//
// A canceled ctx (Ctrl+C) never interrupts a running change: the steps are executed on a context that
// is not canceled with ctx, so the DDL is not cut in the middle, and the cancel is looked at before each
// step starts. The steps that have not started stay skipped, Result.Aborted is AbortInterrupted and
// (without a failure) the error is ErrInterrupted. A cancel while the prompt waits for the answer ends
// the wait the same way.
//
// A barrier node (Step 0) runs nothing, prints nothing and does not read the clock. An invalid graph (a
// dependency on a node that is not before it, steps not numbered 1..N in order) is a programming error
// and panics.
func ExecuteGraph(ctx context.Context, g planner.Graph, b backend.UCBackend, opts ExecOpts, in io.Reader, out io.Writer) (Result, error) {
	total := len(g.Steps)
	res := Result{Total: total}
	if total == 0 {
		return res, nil
	}
	checkGraph(g)
	now := opts.Now
	if now == nil {
		now = time.Now
	}

	if ctx.Err() != nil { // canceled before anything started: no prompt, no step
		res.Skipped = total
		res.Aborted = AbortInterrupted
		return res, ErrInterrupted
	}

	if !opts.AutoApprove && hasDestructive(g.Steps) {
		if aborted, err := confirm(ctx, in, out); err != nil {
			res.Skipped = total
			res.Aborted = aborted
			return res, err
		}
	}

	workers := Workers(opts.Parallelism, total)
	if workers > 1 {
		_, _ = fmt.Fprintf(out, "Running up to %d steps at a time; each line is printed when its step finishes, so the order can differ from the plan.\n", workers)
	}

	begin := now()
	// The running change must not be cut by the cancel of ctx; it keeps the values of ctx.
	r := runner{g: g, b: b, now: now, stepCtx: context.WithoutCancel(ctx), out: out, res: &res, workers: workers}
	interrupted := r.run(ctx)
	res.Skipped = total - res.Applied - len(res.Failures)
	res.Elapsed = now().Sub(begin)
	if interrupted {
		res.Aborted = AbortInterrupted
	}
	switch {
	case len(res.Failures) > 0:
		f := res.Failures[0]
		return res, &ApplyError{Change: f.Change, Err: f.Err}
	case interrupted:
		return res, ErrInterrupted
	}
	return res, nil
}

// runner is the state of one ExecuteGraph run after the prompt: the graph, the number of workers and
// the result it fills. Only the goroutine that calls run touches res and out.
type runner struct {
	g       planner.Graph
	b       backend.UCBackend
	now     func() time.Time
	stepCtx context.Context
	out     io.Writer
	res     *Result
	workers int // Workers(Parallelism, steps)
}

// stepDone is the outcome of one step, handed from the worker to the scheduler. A panicked step carries
// the recovered value in pv.
type stepDone struct {
	node, step int
	took       string
	err        error
	panicked   bool
	pv         any
	stack      []byte // the stack of the worker at the panic, for panicked steps
}

// StepPanic is the value ExecuteGraph panics with when a worker goroutine panicked (with more than one
// worker): Value is the original value of the panic and Stack the stack of the worker goroutine at that
// moment, which a plain re-panic in another goroutine would lose. Error prints both.
type StepPanic struct {
	Step  int
	Value any
	Stack []byte
}

// Error says which step panicked, with the original value, then the stack of the worker.
func (p *StepPanic) Error() string {
	return fmt.Sprintf("executor: step %d panicked: %v\n\nstack of the worker:\n%s", p.Step, p.Value, p.Stack)
}

// Unwrap returns the original value when it is an error.
func (p *StepPanic) Unwrap() error {
	err, _ := p.Value.(error)
	return err
}

// schedule is the readiness of the graph nodes and the steps in flight; the scheduler goroutine owns it.
type schedule struct {
	r           *runner
	remaining   []int   // unfinished dependencies per node
	dependents  [][]int // the nodes that wait for a node
	ready       []int   // nodes whose dependencies are done and that did not start yet
	results     chan stepDone
	running     int
	stopped     bool // a step failed or panicked: no new step starts
	interrupted bool // the cancel of ctx was seen before a step could start
	panics      []stepDone
}

func newSchedule(r *runner) *schedule {
	n := len(r.g.Nodes)
	s := &schedule{
		r:          r,
		remaining:  make([]int, n),
		dependents: make([][]int, n),
		// room for every worker: a worker never blocks on the hand-over
		results: make(chan stepDone, r.workers),
	}
	for i, node := range r.g.Nodes {
		s.remaining[i] = len(node.Deps)
		for _, d := range node.Deps {
			s.dependents[d] = append(s.dependents[d], i)
		}
		if s.remaining[i] == 0 {
			s.ready = append(s.ready, i)
		}
	}
	return s
}

// release marks node i done: the nodes that waited only for it become ready.
func (s *schedule) release(i int) {
	for _, d := range s.dependents[i] {
		if s.remaining[d]--; s.remaining[d] == 0 {
			s.ready = append(s.ready, d)
		}
	}
}

// run executes the nodes, the ready one with the smallest index first, up to workers steps at the same
// time, until none is left to start or a step fails or ctx is canceled before a step; the steps that
// are running are always waited for. It reports the cancel.
func (r *runner) run(ctx context.Context) (interrupted bool) {
	s := newSchedule(r)
	for {
		s.startReady(ctx)
		if s.running == 0 {
			break
		}
		s.collect()
	}
	slices.Sort(r.res.AppliedSteps)
	slices.SortFunc(r.res.Failures, func(a, b Failure) int { return a.Step - b.Step })
	s.repanic()
	return s.interrupted
}

// startReady starts ready steps while there is a free worker. A barrier (Step 0) is released at once: it
// runs nothing, prints nothing, does not read the clock and does not look at ctx.
func (s *schedule) startReady(ctx context.Context) {
	for !s.stopped && !s.interrupted && s.running < s.r.workers && len(s.ready) > 0 {
		i := popMin(&s.ready)
		step := s.r.g.Nodes[i].Step
		if step == 0 {
			s.release(i)
			continue
		}
		if ctx.Err() != nil {
			s.interrupted = true
			return
		}
		s.running++
		s.launch(i, step)
	}
}

// launch runs a step. With one worker it runs in the scheduler goroutine (no goroutine, no recover: a
// panic goes up as it always did); with more, in a goroutine of its own that recovers a panic.
func (s *schedule) launch(i, step int) {
	if s.r.workers == 1 {
		s.results <- s.r.exec(i, step)
		return
	}
	go func() { s.results <- s.r.execRecover(i, step) }()
}

// collect takes the outcome of one finished step and reports it.
func (s *schedule) collect() {
	d := <-s.results
	s.running--
	switch {
	case d.panicked:
		s.panics = append(s.panics, d)
		s.stopped = true
	case d.err != nil:
		s.r.report(d)
		s.stopped = true
	default:
		s.r.report(d)
		s.release(d.node)
	}
}

// repanic raises the panic of the failed worker with the lowest step number in this goroutine, so that
// the command reports it as an internal error (exit code 1) instead of the process dying (exit code 2).
func (s *schedule) repanic() {
	if len(s.panics) == 0 {
		return
	}
	first := slices.MinFunc(s.panics, func(a, b stepDone) int { return a.step - b.step })
	panic(&StepPanic{Step: first.step, Value: first.pv, Stack: first.stack})
}

// exec applies step (1-based) of node i and times it. It touches neither res nor out.
func (r *runner) exec(i, step int) stepDone {
	start := r.now()
	err := r.b.ApplyChange(r.stepCtx, r.g.Steps[step-1])
	return stepDone{node: i, step: step, took: FormatDuration(r.now().Sub(start)), err: err}
}

// execRecover is exec for a worker goroutine: a panic becomes a panicked outcome.
func (r *runner) execRecover(i, step int) (d stepDone) {
	defer func() {
		if v := recover(); v != nil {
			d = stepDone{node: i, step: step, panicked: true, pv: v, stack: debug.Stack()}
		}
	}()
	return r.exec(i, step)
}

// report prints the line of a finished step and records it in the result.
func (r *runner) report(d stepDone) {
	ch := r.g.Steps[d.step-1]
	total := len(r.g.Steps)
	if d.err != nil {
		_, _ = fmt.Fprintf(r.out, "  [%d/%d] failed in %s: %s - %s\n", d.step, total, d.took, ch.ObjectName(), ch.Describe())
		r.res.Failures = append(r.res.Failures, Failure{Step: d.step, Change: ch, Err: d.err})
		return
	}
	r.res.Applied++
	r.res.AppliedSteps = append(r.res.AppliedSteps, d.step)
	_, _ = fmt.Fprintf(r.out, "  [%d/%d] applied in %s: %s - %s\n", d.step, total, d.took, ch.ObjectName(), ch.Describe())
}

// popMin removes and returns the smallest element of the non-empty set.
func popMin(set *[]int) int {
	s := *set
	m := 0
	for k, v := range s {
		if v < s[m] {
			m = k
		}
	}
	v := s[m]
	s[m] = s[len(s)-1]
	*set = s[:len(s)-1]
	return v
}

// checkGraph panics when g breaks the invariants ExecuteGraph relies on: a dependency must point to a
// lower node index, and the steps must be numbered 1..len(Steps) in node order.
func checkGraph(g planner.Graph) {
	next := 1
	for i, n := range g.Nodes {
		for _, d := range n.Deps {
			if d < 0 || d >= i {
				panic(fmt.Sprintf("executor: invalid graph: node %d depends on node %d", i, d))
			}
		}
		if n.Step == 0 {
			continue
		}
		if n.Step != next {
			panic(fmt.Sprintf("executor: invalid graph: node %d is step %d, want step %d", i, n.Step, next))
		}
		next++
	}
	if next-1 != len(g.Steps) {
		panic(fmt.Sprintf("executor: invalid graph: %d steps in the nodes, %d changes", next-1, len(g.Steps)))
	}
}

// confirm asks for the confirmation of a destructive plan. It returns nil when the answer is yes,
// otherwise the Aborted value that says why the apply stops and the error to return.
func confirm(ctx context.Context, in io.Reader, out io.Writer) (aborted string, err error) {
	// the prompt stays on the line of the answer (no trailing \n before input)
	_, _ = fmt.Fprint(out, "\nPlan contains destructive changes. Type 'yes' to confirm: ")
	answer, overflow, err := awaitAnswer(ctx, in)
	if errors.Is(err, ErrInterrupted) {
		_, _ = fmt.Fprintln(out) // the prompt has no newline: end its line before the error is printed
		return AbortInterrupted, err
	}
	if !term.IsTerminal(in) { // no Enter was typed, so nothing ended the prompt line: the next output must not stick to it
		_, _ = fmt.Fprintln(out)
	}
	if err != nil {
		if errors.Is(err, ErrCancelled) { // EOF without data: no answer is a refusal
			return AbortDeclined, err
		}
		return AbortInputError, err
	}
	if overflow || answer != "yes" {
		return AbortDeclined, fmt.Errorf("%w by user (got %s)", ErrCancelled, quoteEcho(answer))
	}
	return "", nil
}

// FormatDuration renders a duration for the progress output: milliseconds under a second ("250ms"),
// otherwise seconds with one decimal ("1.6s", "1m2.3s"). A negative duration (a clock that went
// back) is shown as zero.
func FormatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if ms := d.Round(time.Millisecond); ms < time.Second {
		return fmt.Sprintf("%dms", ms.Milliseconds())
	}
	return d.Round(100 * time.Millisecond).String()
}

// answer is the result of one readAnswer.
type answer struct {
	text     string
	overflow bool
	err      error
}

// awaitAnswer reads the confirmation like readAnswer, but gives up with ErrInterrupted as soon as ctx
// is canceled (a read from a terminal does not end on Ctrl+C by itself). The read goes on in its
// goroutine until the input ends; the process is leaving by then.
func awaitAnswer(ctx context.Context, in io.Reader) (text string, overflow bool, err error) {
	if ctx.Err() != nil {
		return "", false, ErrInterrupted
	}
	done := make(chan answer, 1)
	go func() {
		t, o, e := readAnswer(in)
		done <- answer{t, o, e}
	}()
	select {
	case <-ctx.Done():
		return "", false, ErrInterrupted
	case a := <-done:
		return a.text, a.overflow, a.err
	}
}

// maxAnswerBytes is the longest confirmation line that is read; the rest is not consumed.
const maxAnswerBytes = 64 * 1024

// maxEchoRunes is the number of runes of a declined answer shown in the error.
const maxEchoRunes = 64

// readAnswer reads one confirmation line (up to maxAnswerBytes) and returns it trimmed.
// EOF without data is ErrCancelled ("no input"); a line without trailing newline is accepted;
// a line over the limit (overflow=true) is returned as read, untrimmed, and must always be declined
// whatever it contains (its tail is unread, so "yes"+spaces is not a full answer);
// a real read error is returned as "failed to read confirmation" and is not ErrCancelled.
func readAnswer(in io.Reader) (answer string, overflow bool, err error) {
	r := bufio.NewReaderSize(in, maxAnswerBytes)
	line, err := r.ReadSlice('\n')
	switch {
	case err == nil:
	case errors.Is(err, bufio.ErrBufferFull):
		return string(line), true, nil
	case errors.Is(err, io.EOF):
		if len(line) == 0 {
			return "", false, fmt.Errorf("%w: no input", ErrCancelled)
		}
	default:
		return "", false, fmt.Errorf("%w: %s", ErrConfirmRead, diag.ErrText(err))
	}
	return strings.TrimSpace(string(line)), false, nil
}

// quoteEcho renders s with %q-style quoting (invisible characters show as escapes),
// keeping the first maxEchoRunes runes. If s was cut, "..." goes inside the quotes before
// the closing one: got "aaaa...".
func quoteEcho(s string) string {
	n, cut := 0, false
	for i := range s {
		if n == maxEchoRunes {
			s, cut = s[:i], true
			break
		}
		n++
	}
	q := strconv.Quote(s)
	if cut {
		q = q[:len(q)-1] + `..."`
	}
	return q
}

// hasDestructive reports whether any change in plan is destructive.
func hasDestructive(plan []change.Change) bool {
	for _, ch := range plan {
		if ch.IsDestructive() {
			return true
		}
	}
	return false
}
