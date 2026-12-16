// Package executor applies a plan: it asks for confirmation when needed, runs the
// changes through a backend one by one and reports progress and partial failures.
package executor

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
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
	// Now is the clock of the step durations; nil means time.Now. Tests inject their own.
	Now func() time.Time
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
	AbortInterrupted = "interrupted" // the context was canceled (Ctrl+C, SIGTERM): the running step finished, the rest did not start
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
	// Failures are the failed steps, ascending by Step; nil when none failed. The apply stops at the
	// first failure, so there is at most one for now.
	Failures []Failure
	// Aborted is AbortDeclined or AbortInputError when the confirmation stopped the apply before any
	// step ran (Skipped = Total, no failures), AbortInterrupted when the context was canceled (Applied
	// steps ran, Skipped = Total - Applied, no failures); empty otherwise. A cancel that comes when no
	// step is left is not an interruption: the apply is complete.
	Aborted string
	// Elapsed is the time the steps took (from the first step to the last one that ran), by the Now
	// clock; the wait for the confirmation is not included. It is not part of the --json result.
	Elapsed time.Duration
}

// Execute applies plan as the graph planner.BuildGraph builds for it; see ExecuteGraph.
func Execute(ctx context.Context, plan []change.Change, b backend.UCBackend, opts ExecOpts, in io.Reader, out io.Writer) (Result, error) {
	return ExecuteGraph(ctx, planner.BuildGraph(plan), b, opts, in, out)
}

// ExecuteGraph applies the steps of g to the backend, always the ready node with the smallest index
// first (a node is ready when its dependencies are done), so the steps run in the order of the plan.
// If the plan contains destructive changes and AutoApprove is false, it prompts the user for
// confirmation. Fails fast on first error: the failed change is reported on out as
// "[i/N] failed in <time>: ..." and returned as an *ApplyError (and in Result.Failures), the reason is
// not printed here. Returns the result by step and an error on failure or user decline; a declined
// prompt leaves every step skipped and Result.Failures empty. The error is the *ApplyError of the first
// failure if there is one, else ErrInterrupted if the run was interrupted, else nil.
//
// A canceled ctx (Ctrl+C) never interrupts a running change: the step is executed on a context that
// is not canceled with ctx, so the DDL is not cut in the middle, and the cancel is looked at between
// steps. The steps that have not started stay skipped, Result.Aborted is AbortInterrupted and the
// error is ErrInterrupted. A cancel while the prompt waits for the answer ends the wait the same way.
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

	begin := now()
	// The running change must not be cut by the cancel of ctx; it keeps the values of ctx.
	r := runner{g: g, b: b, now: now, stepCtx: context.WithoutCancel(ctx), out: out, res: &res}
	interrupted := r.run(ctx)
	res.Skipped = total - res.Applied - len(res.Failures)
	res.Elapsed = now().Sub(begin)
	switch {
	case len(res.Failures) > 0:
		f := res.Failures[0]
		return res, &ApplyError{Change: f.Change, Err: f.Err}
	case interrupted:
		res.Aborted = AbortInterrupted
		return res, ErrInterrupted
	}
	return res, nil
}

// runner is the state of one ExecuteGraph run after the prompt: the graph, the readiness of its nodes
// and the result it fills.
type runner struct {
	g       planner.Graph
	b       backend.UCBackend
	now     func() time.Time
	stepCtx context.Context
	out     io.Writer
	res     *Result
}

// run executes the nodes, the ready one with the smallest index first, until none is left, a step fails
// or ctx is canceled before a step; it reports the cancel.
func (r *runner) run(ctx context.Context) (interrupted bool) {
	remaining := make([]int, len(r.g.Nodes))
	dependents := make([][]int, len(r.g.Nodes))
	var ready []int
	for i, n := range r.g.Nodes {
		remaining[i] = len(n.Deps)
		for _, d := range n.Deps {
			dependents[d] = append(dependents[d], i)
		}
		if remaining[i] == 0 {
			ready = append(ready, i)
		}
	}
	release := func(i int) {
		for _, d := range dependents[i] {
			if remaining[d]--; remaining[d] == 0 {
				ready = append(ready, d)
			}
		}
	}
	for len(ready) > 0 {
		i := popMin(&ready)
		step := r.g.Nodes[i].Step
		if step == 0 { // a barrier is not a step: nothing to run, print or time
			release(i)
			continue
		}
		if ctx.Err() != nil {
			return true
		}
		if !r.step(step) {
			return false
		}
		release(i)
	}
	return false
}

// step applies step (1-based) and reports whether it succeeded.
func (r *runner) step(step int) bool {
	ch := r.g.Steps[step-1]
	total := len(r.g.Steps)
	start := r.now()
	err := r.b.ApplyChange(r.stepCtx, ch)
	took := FormatDuration(r.now().Sub(start))
	if err != nil {
		_, _ = fmt.Fprintf(r.out, "  [%d/%d] failed in %s: %s - %s\n", step, total, took, ch.TableName(), ch.Describe())
		r.res.Failures = append(r.res.Failures, Failure{Step: step, Change: ch, Err: err})
		return false
	}
	r.res.Applied++
	r.res.AppliedSteps = append(r.res.AppliedSteps, step)
	_, _ = fmt.Fprintf(r.out, "  [%d/%d] applied in %s: %s - %s\n", step, total, took, ch.TableName(), ch.Describe())
	return true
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
