package executor_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ninilich/ucat/internal/backend"
	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/executor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hookBackend is a MockUCBackend whose ApplyChange runs a hook before the mock records the call: the
// hook gets the 1-based number of the step and the context the executor passed.
type hookBackend struct {
	backendtest.MockUCBackend
	hook func(step int, ctx context.Context) error
	n    int
}

func (h *hookBackend) ApplyChange(ctx context.Context, ch change.Change) error {
	h.n++
	if h.hook != nil {
		if err := h.hook(h.n, ctx); err != nil {
			return err
		}
	}
	return h.MockUCBackend.ApplyChange(ctx, ch)
}

var _ backend.UCBackend = (*hookBackend)(nil)

func addColPlan(n int) []change.Change {
	plan := make([]change.Change, n)
	for i := range plan {
		plan[i] = &change.AddColumnChange{Base: change.Base{Table: tablePathFixture()}, Column: config.Column{Name: fmt.Sprintf("c%d", i), Type: typSTRING}}
	}
	return plan
}

// A cancel during step 2 of 4: the step is finished on a context that is not canceled, step 3 and 4 never start.
func TestExecute_Interrupt_BetweenSteps(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var seenErrInStep []error
	b := &hookBackend{hook: func(step int, stepCtx context.Context) error {
		if step == 2 {
			cancel() // Ctrl+C arrives while the DDL runs
			seenErrInStep = append(seenErrInStep, stepCtx.Err())
		}
		return nil
	}}
	var out bytes.Buffer
	res, err := executor.Execute(ctx, addColPlan(4), b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), &out)

	require.ErrorIs(t, err, executor.ErrInterrupted)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, executor.Result{Total: 4, Applied: 2, Skipped: 2, AppliedSteps: []int{1, 2}, Aborted: executor.AbortInterrupted}, res)
	assert.Equal(t, []error{nil}, seenErrInStep, "the running step must not see the cancel")
	assert.Len(t, b.RecordedCalls(), 2)
	assert.Len(t, appliedLines(out.String()), 2)
	assert.NotContains(t, out.String(), "[3/4]")
}

// The cancel comes while the last step runs: nothing is left to skip, so the apply is complete.
func TestExecute_Interrupt_OnLastStepIsComplete(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := &hookBackend{hook: func(step int, _ context.Context) error {
		if step == 3 {
			cancel()
		}
		return nil
	}}
	res, err := executor.Execute(ctx, addColPlan(3), b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), io.Discard)

	require.NoError(t, err)
	assert.Equal(t, executor.Result{Total: 3, Applied: 3, AppliedSteps: []int{1, 2, 3}}, res)
	assert.Len(t, b.RecordedCalls(), 3)
}

// The cancel comes while the first step runs: that step is applied, the rest is skipped.
func TestExecute_Interrupt_OnFirstStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := &hookBackend{hook: func(step int, _ context.Context) error {
		if step == 1 {
			cancel()
		}
		return nil
	}}
	res, err := executor.Execute(ctx, addColPlan(2), b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), io.Discard)

	require.ErrorIs(t, err, executor.ErrInterrupted)
	assert.Equal(t, executor.Result{Total: 2, Applied: 1, Skipped: 1, AppliedSteps: []int{1}, Aborted: executor.AbortInterrupted}, res)
}

// A context canceled before the first step: no step runs, every step is skipped.
func TestExecute_Interrupt_BeforeFirstStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b := &hookBackend{}
	var out bytes.Buffer
	res, err := executor.Execute(ctx, addColPlan(3), b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), &out)

	require.ErrorIs(t, err, executor.ErrInterrupted)
	assert.Equal(t, executor.Result{Total: 3, Skipped: 3, Aborted: executor.AbortInterrupted}, res)
	assert.Empty(t, b.RecordedCalls())
	assert.Empty(t, out.String())
}

// Before the first step with a destructive plan: the prompt is not even shown.
func TestExecute_Interrupt_BeforePromptShowsNoPrompt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	res, err := executor.Execute(ctx, []change.Change{dropTableChange()}, &hookBackend{}, executor.ExecOpts{Now: frozenNow}, strings.NewReader("yes\n"), &out)

	require.ErrorIs(t, err, executor.ErrInterrupted)
	assert.Equal(t, executor.Result{Total: 1, Skipped: 1, Aborted: executor.AbortInterrupted}, res)
	assert.Empty(t, out.String())
}

// A cancel while the prompt waits for the answer ends the wait: nothing runs, the answer is not needed. The
// second row cancels at the moment the prompt is written, before the read starts: the input is never read.
func TestExecute_Interrupt_DuringPrompt(t *testing.T) {
	t.Run("cancel while the read waits", func(t *testing.T) { runPromptCancel(t, false) })
	t.Run("already canceled when the read would start", func(t *testing.T) { runPromptCancel(t, true) })
}

type promptOutcome struct {
	res executor.Result
	err error
}

// runPromptCancel runs a destructive plan whose prompt is canceled either while the read waits or by the
// writer at the moment the prompt is written, and checks what Execute reports.
func runPromptCancel(t *testing.T, cancelOnWrite bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	reading := make(chan struct{})
	var once sync.Once
	in := readerFunc(func(p []byte) (int, error) {
		once.Do(func() { close(reading) })
		return pr.Read(p)
	})
	b := &hookBackend{}
	var out bytes.Buffer // written by Execute only; read after it returned
	var w io.Writer = &out
	if cancelOnWrite {
		w = writerFunc(func(p []byte) (int, error) {
			if strings.Contains(string(p), "Type 'yes' to confirm") {
				cancel()
			}
			return out.Write(p)
		})
	}
	done := make(chan promptOutcome, 1)
	go func() {
		res, err := executor.Execute(ctx, []change.Change{dropTableChange()}, b, executor.ExecOpts{Now: frozenNow}, in, w)
		done <- promptOutcome{res, err}
	}()
	if !cancelOnWrite {
		<-reading // the prompt is waiting for input
		cancel()
	}

	select {
	case o := <-done:
		require.ErrorIs(t, o.err, executor.ErrInterrupted)
		assert.Equal(t, executor.Result{Total: 1, Skipped: 1, Aborted: executor.AbortInterrupted}, o.res)
		assert.Empty(t, b.RecordedCalls())
		assert.True(t, strings.HasSuffix(out.String(), "Type 'yes' to confirm: \n"), "the prompt line is ended before the error: %q", out.String())
		assertReadStarted(t, reading, !cancelOnWrite)
	case <-time.After(10 * time.Second):
		t.Fatal("Execute did not return after the cancel")
	}
}

// assertReadStarted checks whether the input was read (the channel is closed by the first Read).
func assertReadStarted(t *testing.T, reading <-chan struct{}, want bool) {
	t.Helper()
	select {
	case <-reading:
		assert.True(t, want, "the input was read although the context was already canceled")
	default:
		assert.False(t, want, "the input was never read")
	}
}

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// A step that fails while the cancel arrives is a failure: the reason is not hidden behind "interrupted".
func TestExecute_Interrupt_FailedStepWins(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boom := errors.New("boom")
	b := &hookBackend{hook: func(step int, _ context.Context) error {
		if step == 2 {
			cancel()
			return boom
		}
		return nil
	}}
	res, err := executor.Execute(ctx, addColPlan(4), b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), io.Discard)

	var applyErr *executor.ApplyError
	require.ErrorAs(t, err, &applyErr)
	assert.NotErrorIs(t, err, executor.ErrInterrupted)
	require.Len(t, res.Failures, 1)
	assert.Equal(t, 2, res.Failures[0].Step)
	assert.Equal(t, []int{1}, res.AppliedSteps)
	assert.Equal(t, 1, res.Applied)
	assert.Equal(t, 2, res.Skipped)
	assert.Empty(t, res.Aborted)
}

// A confirmed destructive plan is interrupted between steps like any other.
func TestExecute_Interrupt_AfterConfirmation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := &hookBackend{hook: func(_ int, _ context.Context) error {
		cancel()
		return nil
	}}
	plan := append([]change.Change{dropTableChange()}, addColPlan(2)...)
	res, err := executor.Execute(ctx, plan, b, executor.ExecOpts{Now: frozenNow}, strings.NewReader("yes\n"), io.Discard)

	require.ErrorIs(t, err, executor.ErrInterrupted)
	assert.Equal(t, executor.Result{Total: 3, Applied: 1, Skipped: 2, AppliedSteps: []int{1}, Aborted: executor.AbortInterrupted}, res)
}

type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// A cancel that comes while the last step before the barrier runs: the barrier is not a step, so the
// interruption counts on the destructive step after it (Skipped = Total - Applied), nothing failed.
func TestExecute_Interrupt_BeforeBarrier(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := &hookBackend{hook: func(step int, _ context.Context) error {
		if step == 2 { // the last non-destructive step
			cancel()
		}
		return nil
	}}
	plan := []change.Change{addColChange(), addColChange(), dropColChange(), dropTableChange()}
	var out bytes.Buffer
	res, err := executor.Execute(ctx, plan, b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), &out)

	require.ErrorIs(t, err, executor.ErrInterrupted)
	assert.Equal(t, executor.Result{Total: 4, Applied: 2, Skipped: 2, AppliedSteps: []int{1, 2}, Aborted: executor.AbortInterrupted}, res)
	assert.Len(t, b.RecordedCalls(), 2, "no destructive step starts after the cancel")
	assert.NotContains(t, out.String(), "[3/4]")
}

// The last non-destructive step fails: the barrier is never released, the destructive steps stay skipped.
func TestExecute_Graph_FailBeforeBarrier_DestructiveSkipped(t *testing.T) {
	b := &failOnNthBackend{MockUCBackend: &backendtest.MockUCBackend{}, n: 2}
	plan := []change.Change{addColChange(), addColChange(), dropColChange(), dropTableChange()}
	var out bytes.Buffer
	res, err := executor.Execute(context.Background(), plan, b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), &out)

	var applyErr *executor.ApplyError
	require.ErrorAs(t, err, &applyErr)
	assert.Same(t, plan[1], applyErr.Change)
	assert.Equal(t, 2, b.count, "no destructive step is attempted")
	assert.Equal(t, 4, res.Total)
	assert.Equal(t, 1, res.Applied)
	assert.Equal(t, 2, res.Skipped)
	assert.Equal(t, []int{1}, res.AppliedSteps)
	require.Len(t, res.Failures, 1)
	assert.Equal(t, 2, res.Failures[0].Step)
	assert.Contains(t, out.String(), "[2/4] failed in")
	assert.NotContains(t, out.String(), "[3/4]")
}

// The helpers below drive the parallel executor deterministically: every step blocks in the backend until
// the test opens its gate, so the test decides which steps run at the same time and in which order they
// finish. Nothing waits for time to pass; the 10s limit only turns a hang into a failure.

const hangLimit = 10 * time.Second

// stepKey names a change in a gate: its table and what it does (unique within the plans of the tests).
func stepKey(ch change.Change) string { return ch.ObjectName() + " " + ch.Describe() }

// gate is the hook of a MockUCBackend: ApplyChange announces the step on started, waits for open (or
// openAll) and then returns the error set with failing, or panics when panicking was set.
type gate struct {
	b       *backendtest.MockUCBackend
	started chan string

	mu              sync.Mutex
	rel             map[string]chan struct{}
	opened          map[string]bool
	fail            map[string]error
	panics          map[string]any
	finished        int            // steps that left the gate
	finishedAtStart map[string]int // finished at the moment a step entered the gate
	ctxErr          map[string]error
}

// newGate gates every step of plan; the gate is opened by the test cleanup at the latest.
func newGate(t *testing.T, plan []change.Change) *gate {
	t.Helper()
	g := &gate{
		b: &backendtest.MockUCBackend{}, started: make(chan string, 4*len(plan)+4),
		rel: map[string]chan struct{}{}, opened: map[string]bool{}, fail: map[string]error{},
		panics: map[string]any{}, finishedAtStart: map[string]int{}, ctxErr: map[string]error{},
	}
	for _, ch := range plan {
		g.rel[stepKey(ch)] = make(chan struct{})
	}
	g.b.SetApplyHook(g.hook)
	t.Cleanup(g.openAll)
	return g
}

func (g *gate) hook(ctx context.Context, ch change.Change) error {
	key := stepKey(ch)
	g.mu.Lock()
	g.finishedAtStart[key] = g.finished
	wait := g.rel[key]
	g.mu.Unlock()
	g.started <- key
	if wait != nil {
		select {
		case <-wait:
		case <-time.After(hangLimit):
			return errors.New("test hang: the gate of " + key + " was never opened")
		}
	}
	g.mu.Lock()
	g.finished++
	g.ctxErr[key] = ctx.Err()
	err, pv := g.fail[key], g.panics[key]
	g.mu.Unlock()
	if pv != nil {
		panic(pv)
	}
	return err
}

// failing makes the step fail with err once its gate opens; panicking makes it panic instead.
func (g *gate) failing(ch change.Change, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fail[stepKey(ch)] = err
}

func (g *gate) panicking(ch change.Change, v any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.panics[stepKey(ch)] = v
}

// open lets the step finish (once).
func (g *gate) open(ch change.Change) { g.openKey(stepKey(ch)) }

func (g *gate) openKey(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if c, ok := g.rel[key]; ok && !g.opened[key] {
		g.opened[key] = true
		close(c)
	}
}

func (g *gate) openAll() {
	g.mu.Lock()
	keys := make([]string, 0, len(g.rel))
	for k := range g.rel {
		keys = append(keys, k)
	}
	g.mu.Unlock()
	for _, k := range keys {
		g.openKey(k)
	}
}

// awaitStarted takes the next n announcements, in the order they came.
func (g *gate) awaitStarted(t *testing.T, n int) []string {
	t.Helper()
	got := make([]string, 0, n)
	for len(got) < n {
		select {
		case k := <-g.started:
			got = append(got, k)
		case <-time.After(hangLimit):
			require.FailNowf(t, "hang", "only %d of %d steps started: %v", len(got), n, got)
		}
	}
	return got
}

// assertNoStart waits (synctest.Wait) until every goroutine of the bubble is blocked and checks that no
// step has entered the backend since the last announcement was taken: a start that should not happen
// cannot hide in a goroutine that has not run yet. Call it inside synctest.Test only.
func (g *gate) assertNoStart(t *testing.T, msg string) {
	t.Helper()
	synctest.Wait()
	assert.Empty(t, g.started, msg)
}

// lineWriter is the out of a parallel run: the test can wait for a line while the run goes on.
type lineWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	lines chan string
}

func newLineWriter() *lineWriter { return &lineWriter{lines: make(chan string, 256)} }

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.buf.Write(p)
	w.mu.Unlock()
	w.lines <- string(p)
	return len(p), nil
}

func (w *lineWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// awaitLine returns when a write that contains want has been made (writes that came before are passed over).
func (w *lineWriter) awaitLine(t *testing.T, want string) {
	t.Helper()
	for {
		select {
		case l := <-w.lines:
			if strings.Contains(l, want) {
				return
			}
		case <-time.After(hangLimit):
			require.FailNowf(t, "hang", "no output line with %q; got %q", want, w.String())
		}
	}
}

// outcome is what ExecuteGraph returned, or the value it panicked with.
type outcome struct {
	res executor.Result
	err error
	pv  any
}

// runAsync runs the plan with the given Parallelism (auto-approved, frozen clock) in a goroutine of its
// own; a panic of ExecuteGraph in that goroutine is caught and handed over as outcome.pv.
func runAsync(ctx context.Context, plan []change.Change, parallelism int, b backend.UCBackend, out io.Writer) <-chan outcome {
	done := make(chan outcome, 1)
	go func() {
		var o outcome
		defer func() {
			o.pv = recover()
			done <- o
		}()
		o.res, o.err = executor.Execute(ctx, plan, b, executor.ExecOpts{AutoApprove: true, Now: frozenNow, Parallelism: parallelism}, strings.NewReader(""), out)
	}()
	return done
}

func awaitOutcome(t *testing.T, done <-chan outcome) outcome {
	t.Helper()
	select {
	case o := <-done:
		return o
	case <-time.After(hangLimit):
		require.FailNow(t, "hang: Execute did not return")
		return outcome{}
	}
}

// indepPlan is n steps on n different tables: no step waits for another.
func indepPlan(n int) []change.Change {
	plan := make([]change.Change, n)
	for i := range plan {
		plan[i] = addColOn(change.TablePath{Catalog: litProd, Schema: litSilver, Name: fmt.Sprintf("t%d", i+1)}, "c")
	}
	return plan
}

// startedAre checks the announcements are exactly these steps of plan (1-based), in any order.
func startedAre(t *testing.T, plan []change.Change, got []string, steps ...int) {
	t.Helper()
	want := make([]string, len(steps))
	for i, s := range steps {
		want[i] = stepKey(plan[s-1])
	}
	assert.ElementsMatch(t, want, got)
}

// The most steps that run at the same time is Workers(N, steps): the gate blocks the first W steps, no
// other one starts until one of them finishes, and the backend never saw more than W calls at once.
func TestExecute_Parallel_InFlightBoundedByWorkers(t *testing.T) {
	for name, tc := range map[string]struct{ parallelism, steps, want int }{
		"fewer workers than steps": {2, 3, 2},
		"three of five":            {3, 5, 3},
		"more workers than steps":  {8, 3, 3},
		"huge parallelism":         {1000000, 4, 4},
		"one worker is sequential": {1, 3, 1},
		"zero is one worker":       {0, 3, 1},
		"negative counts as one":   {-5, 3, 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				plan := indepPlan(tc.steps)
				g := newGate(t, plan)
				out := newLineWriter()
				done := runAsync(context.Background(), plan, tc.parallelism, g.b, out)

				first := g.awaitStarted(t, tc.want) // W steps enter the backend together, all blocked
				assert.Equal(t, tc.want, g.b.MaxInFlight(), "the gate holds W calls at once: the bound is reached")
				if tc.want < tc.steps {
					g.assertNoStart(t, "no step beyond W starts while W are blocked")
				}
				if tc.want == 1 {
					startedAre(t, plan, first, 1)
				}
				g.openAll()
				o := awaitOutcome(t, done)

				require.Nil(t, o.pv)
				require.NoError(t, o.err)
				assert.Equal(t, tc.want, g.b.MaxInFlight(), "never more than W calls at once")
				assert.Equal(t, tc.steps, o.res.Applied)
				assert.Len(t, g.b.RecordedCalls(), tc.steps)
			})
		})
	}
}

// The steps of one table keep their order: the second step of a table does not start before the first one
// finished, while the other table goes on; per table the backend sees the steps in plan order.
func TestExecute_Parallel_SameTableKeepsOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, c := tablePathFixture(), otherTable()
		plan := []change.Change{addColOn(a, "x"), addColOn(c, "y"), addColOn(a, "z"), addColOn(c, "u"), addColOn(a, "v")}
		g := newGate(t, plan)
		done := runAsync(context.Background(), plan, 4, g.b, newLineWriter())

		startedAre(t, plan, g.awaitStarted(t, 2), 1, 2) // only the first step of each table can start, with 4 workers free
		g.assertNoStart(t, "the later steps of a table wait for the earlier one")
		g.open(plan[1]) // table c: its second step starts, table a is still on its first
		startedAre(t, plan, g.awaitStarted(t, 1), 4)
		g.assertNoStart(t, "step 5 waits for steps 1 and 3")
		g.open(plan[0])
		startedAre(t, plan, g.awaitStarted(t, 1), 3)
		g.openAll()
		startedAre(t, plan, g.awaitStarted(t, 1), 5)
		o := awaitOutcome(t, done)

		require.NoError(t, o.err)
		assert.Equal(t, 2, g.b.MaxInFlight(), "two chains: never more than two at once, although 4 workers are free")
		perKey := map[string][]string{}
		for _, call := range g.b.RecordedCalls() {
			perKey[call.Key] = append(perKey[call.Key], call.Describe)
		}
		wantPerKey := map[string][]string{}
		for _, ch := range plan {
			wantPerKey[ch.GroupKey()] = append(wantPerKey[ch.GroupKey()], ch.Describe())
		}
		assert.Equal(t, wantPerKey, perKey)
		assert.Equal(t, []int{1, 2, 3, 4, 5}, o.res.AppliedSteps)
	})
}

// plan with two destructive steps behind three steps of two tables.
func barrierPlan() []change.Change {
	a, c := tablePathFixture(), otherTable()
	return []change.Change{addColOn(a, "x"), addColOn(c, "y"), addColOn(a, "z"), dropColChange(), &change.DropTableChange{Base: change.Base{Table: c}}}
}

// No destructive step starts before every other step has finished (workers are free, so only the barrier
// holds them back); a failed step means no drop is ever started.
func TestExecute_Parallel_DestructiveAfterBarrier(t *testing.T) {
	t.Run("all succeed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			plan := barrierPlan()
			g := newGate(t, plan)
			out := newLineWriter()
			done := runAsync(context.Background(), plan, 5, g.b, out)
			g.open(plan[3]) // the drops do not wait in the backend: only the scheduler can hold them back
			g.open(plan[4])

			startedAre(t, plan, g.awaitStarted(t, 2), 1, 2)
			g.open(plan[0])
			startedAre(t, plan, g.awaitStarted(t, 1), 3)
			g.open(plan[1])
			out.awaitLine(t, "[2/5] applied in") // step 3 is the only one left: a drop that started now started too early
			g.assertNoStart(t, "no drop starts while step 3 runs")
			g.open(plan[2])
			startedAre(t, plan, g.awaitStarted(t, 2), 4, 5)
			o := awaitOutcome(t, done)

			require.NoError(t, o.err)
			assert.Equal(t, []int{1, 2, 3, 4, 5}, o.res.AppliedSteps)
			for _, drop := range plan[3:] {
				assert.GreaterOrEqual(t, g.finishedAtStart[stepKey(drop)], 3, "the drop started after the three other steps had finished")
			}
		})
	})
	t.Run("non-destructive step fails", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			plan := barrierPlan()
			g := newGate(t, plan)
			g.failing(plan[1], errors.New("boom"))
			out := newLineWriter()
			done := runAsync(context.Background(), plan, 5, g.b, out)

			g.awaitStarted(t, 2)
			g.open(plan[1])
			out.awaitLine(t, "[2/5] failed in")
			g.openAll()
			o := awaitOutcome(t, done)
			g.assertNoStart(t, "neither the third step nor a drop started")

			var applyErr *executor.ApplyError
			require.ErrorAs(t, o.err, &applyErr)
			assert.Len(t, g.b.RecordedCalls(), 2, "neither the third step nor a drop started")
			assert.Equal(t, executor.Result{
				Total: 5, Applied: 1, Skipped: 3, AppliedSteps: []int{1},
				Failures: []executor.Failure{{Step: 2, Change: plan[1], Err: errors.New("boom")}},
			}, o.res)
		})
	})
}

// After the first failure no new step starts: the running ones finish and are counted, the ready step that
// was waiting for a free worker never starts. A step that waits for the failed one (same table) never starts.
func TestExecute_Parallel_FailureStopsNewStarts(t *testing.T) {
	t.Run("independent steps", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			plan := indepPlan(4)
			g := newGate(t, plan)
			g.failing(plan[1], errors.New("boom"))
			out := newLineWriter()
			done := runAsync(context.Background(), plan, 3, g.b, out)

			startedAre(t, plan, g.awaitStarted(t, 3), 1, 2, 3)
			g.open(plan[1]) // step 2 fails while 1 and 3 still run: a worker is free, step 4 is ready
			out.awaitLine(t, "[2/4] failed in")
			g.open(plan[0])
			g.open(plan[2])
			o := awaitOutcome(t, done)

			require.Nil(t, o.pv)
			var applyErr *executor.ApplyError
			require.ErrorAs(t, o.err, &applyErr)
			assert.Same(t, plan[1], applyErr.Change)
			assert.Len(t, g.b.RecordedCalls(), 3, "step 4 never starts")
			assert.Equal(t, []int{1, 3}, o.res.AppliedSteps, "the steps that were running finish and count")
			require.Len(t, o.res.Failures, 1)
			assert.Equal(t, 2, o.res.Failures[0].Step)
			assert.Equal(t, 1, o.res.Skipped)
			assert.Empty(t, o.res.Aborted)
		})
	})
	t.Run("dependent of the failed step", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			a, c := tablePathFixture(), otherTable()
			plan := []change.Change{addColOn(a, "x"), addColOn(c, "y"), addColOn(a, "z")}
			g := newGate(t, plan)
			g.failing(plan[0], errors.New("boom"))
			out := newLineWriter()
			done := runAsync(context.Background(), plan, 2, g.b, out)

			startedAre(t, plan, g.awaitStarted(t, 2), 1, 2)
			g.open(plan[0])
			out.awaitLine(t, "[1/3] failed in")
			g.openAll()
			o := awaitOutcome(t, done)

			require.Error(t, o.err)
			assert.Len(t, g.b.RecordedCalls(), 2, "the second step of the failed table never starts")
			assert.Equal(t, []int{2}, o.res.AppliedSteps)
			assert.Equal(t, 1, o.res.Skipped)
		})
	})
}

// The steps finish in reverse order and two of them fail: Failures and AppliedSteps still ascend by step
// number, every failure is there, the error is the one of the lowest failed step, and the lines of the
// steps come in the order they finished with the number of the step in the plan.
func TestExecute_Parallel_ReverseCompletion_SortedResultAndLines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		plan := indepPlan(4)
		g := newGate(t, plan)
		boom2, boom4 := errors.New("boom 2"), errors.New("boom 4")
		g.failing(plan[1], boom2)
		g.failing(plan[3], boom4)
		out := newLineWriter()
		done := runAsync(context.Background(), plan, 4, g.b, out)

		g.awaitStarted(t, 4)
		for _, step := range []int{4, 2, 3, 1} { // finish one at a time, the next one only after the line of the previous
			g.open(plan[step-1])
			out.awaitLine(t, fmt.Sprintf("[%d/4]", step))
		}
		o := awaitOutcome(t, done)

		var applyErr *executor.ApplyError
		require.ErrorAs(t, o.err, &applyErr)
		assert.Same(t, plan[1], applyErr.Change, "the error is the one of the lowest failed step")
		assert.ErrorIs(t, o.err, boom2)
		assert.Equal(t, executor.Result{
			Total: 4, Applied: 2, Skipped: 0, AppliedSteps: []int{1, 3},
			Failures: []executor.Failure{{Step: 2, Change: plan[1], Err: boom2}, {Step: 4, Change: plan[3], Err: boom4}},
		}, o.res)

		lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
		require.Len(t, lines, 5)
		assert.Equal(t, "Running up to 4 steps at a time; each line is printed when its step finishes, so the order can differ from the plan.", lines[0])
		for i, step := range []int{4, 2, 3, 1} {
			verb := "applied"
			if step%2 == 0 {
				verb = "failed"
			}
			assert.Equal(t, fmt.Sprintf("  [%d/4] %s in 0ms: %s - %s", step, verb, plan[step-1].ObjectName(), plan[step-1].Describe()), lines[i+1])
		}
		assert.Equal(t, 2, strings.Count(out.String(), "failed in"), "one failed line per failed step")
	})
}

// A panic in the backend of a worker is not lost and does not kill the process: the steps that were running
// finish (their lines are printed), then the panic is raised again in the goroutine that called Execute.
// With one worker the step runs in that goroutine and the panic goes up as it is.
func TestExecute_Parallel_WorkerPanicIsRaisedInCaller(t *testing.T) {
	t.Run("two workers", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			plan := indepPlan(2) // two steps only: no third step whose start would depend on which outcome comes first
			g := newGate(t, plan)
			g.panicking(plan[1], "kaboom")
			out := newLineWriter()
			done := runAsync(context.Background(), plan, 2, g.b, out)

			startedAre(t, plan, g.awaitStarted(t, 2), 1, 2)
			g.open(plan[1]) // the worker of step 2 panics while step 1 runs
			g.open(plan[0])
			o := awaitOutcome(t, done)

			sp, ok := o.pv.(*executor.StepPanic)
			require.True(t, ok, "the panic is a *StepPanic: %T", o.pv)
			assert.Equal(t, 2, sp.Step)
			assert.Equal(t, "kaboom", sp.Value)
			assert.Contains(t, out.String(), "[1/2] applied in", "the step that was running finished and printed")
			// Mutations caught: the stack not captured in the worker (empty or of the caller), Error() without the
			// value or the stack, the value converted to a string.
			assert.Contains(t, string(sp.Stack), "(*gate).hook", "the stack is the worker's, with the panicking function")
			assert.Contains(t, sp.Error(), "step 2 panicked: kaboom")
			assert.Contains(t, sp.Error(), "(*gate).hook", "Error() carries the stack")
			var viaAs *executor.StepPanic
			assert.True(t, errors.As(error(sp), &viaAs))
			assert.NoError(t, sp.Unwrap(), "a string value has nothing to unwrap")
		})
	})
	t.Run("error value is unwrapped", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			boom := errors.New("boom")
			plan := indepPlan(2)
			g := newGate(t, plan)
			g.panicking(plan[1], boom)
			done := runAsync(context.Background(), plan, 2, g.b, newLineWriter())

			startedAre(t, plan, g.awaitStarted(t, 2), 1, 2)
			g.open(plan[1])
			g.open(plan[0])
			o := awaitOutcome(t, done)

			sp, ok := o.pv.(*executor.StepPanic)
			require.True(t, ok, "%T", o.pv)
			assert.Same(t, boom, sp.Value, "the original value, not its text")
			assert.ErrorIs(t, sp, boom)
			assert.Contains(t, sp.Error(), "boom")
		})
	})
	t.Run("one worker", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			plan := indepPlan(2)
			g := newGate(t, plan)
			g.panicking(plan[0], "kaboom")
			g.openAll()
			var got any
			func() {
				defer func() { got = recover() }()
				_, _ = executor.Execute(context.Background(), plan, g.b, executor.ExecOpts{AutoApprove: true, Now: frozenNow, Parallelism: 1}, strings.NewReader(""), io.Discard)
			}()
			assert.Equal(t, "kaboom", got, "as before: the value of the panic, not wrapped")
		})
	})
}

// A cancel while steps run: the running ones are waited for on a context that is not canceled, no new step
// starts. Without a failed step the error is ErrInterrupted; with one, the failure is reported next to
// "aborted"; a cancel that comes after a failure or when nothing is left to start is not an interruption.
func TestExecute_Parallel_Interrupt(t *testing.T) {
	setup := func(t *testing.T, steps, parallelism int) (context.CancelFunc, []change.Change, *gate, *lineWriter, <-chan outcome) {
		plan := indepPlan(steps)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		g := newGate(t, plan)
		out := newLineWriter()
		done := runAsync(ctx, plan, parallelism, g.b, out)
		g.awaitStarted(t, parallelism)
		return cancel, plan, g, out, done
	}
	t.Run("only the cancel", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			cancel, plan, g, _, done := setup(t, 4, 2)
			cancel()
			g.openAll()
			o := awaitOutcome(t, done)

			require.ErrorIs(t, o.err, executor.ErrInterrupted)
			assert.Equal(t, executor.Result{Total: 4, Applied: 2, Skipped: 2, AppliedSteps: []int{1, 2}, Aborted: executor.AbortInterrupted}, o.res)
			assert.Len(t, g.b.RecordedCalls(), 2)
			for _, ch := range plan[:2] {
				assert.NoError(t, g.ctxErr[stepKey(ch)], "a running step does not see the cancel")
			}
		})
	})
	t.Run("cancel then a running step fails", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			cancel, plan, g, out, done := setup(t, 4, 2)
			g.failing(plan[1], errors.New("boom"))
			cancel()
			g.open(plan[0]) // the scheduler sees the cancel when it wants to start step 3
			out.awaitLine(t, "[1/4] applied in")
			g.open(plan[1])
			o := awaitOutcome(t, done)

			var applyErr *executor.ApplyError
			require.ErrorAs(t, o.err, &applyErr)
			assert.NotErrorIs(t, o.err, executor.ErrInterrupted)
			assert.Equal(t, executor.AbortInterrupted, o.res.Aborted, "interrupted and failed at the same time: both are in the result")
			require.Len(t, o.res.Failures, 1)
			assert.Equal(t, 2, o.res.Failures[0].Step)
			assert.Equal(t, []int{1}, o.res.AppliedSteps)
			assert.Equal(t, 2, o.res.Skipped)
		})
	})
	t.Run("a failure first, then the cancel", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			cancel, plan, g, out, done := setup(t, 4, 2)
			g.failing(plan[1], errors.New("boom"))
			g.open(plan[1])
			out.awaitLine(t, "[2/4] failed in")
			cancel()
			g.open(plan[0])
			o := awaitOutcome(t, done)

			require.Error(t, o.err)
			assert.NotErrorIs(t, o.err, executor.ErrInterrupted)
			assert.Empty(t, o.res.Aborted, "the failure stopped the run, the cancel did not")
			assert.Len(t, o.res.Failures, 1)
			assert.Equal(t, []int{1}, o.res.AppliedSteps)
		})
	})
	t.Run("every step already started", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			cancel, _, g, _, done := setup(t, 2, 2)
			cancel()
			g.openAll()
			o := awaitOutcome(t, done)

			require.NoError(t, o.err)
			assert.Equal(t, executor.Result{Total: 2, Applied: 2, AppliedSteps: []int{1, 2}}, o.res)
		})
	})
}
