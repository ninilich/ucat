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

	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/executor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failOnNthBackend fails the n-th (1-based) ApplyChange call and counts every attempt.
type failOnNthBackend struct {
	*backendtest.MockUCBackend
	n     int
	mu    sync.Mutex
	count int
}

func (f *failOnNthBackend) attempts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.count
}

func (f *failOnNthBackend) ApplyChange(ctx context.Context, ch change.Change) error {
	f.mu.Lock()
	f.count++
	fail := f.count == f.n
	f.mu.Unlock()
	if fail {
		return fmt.Errorf("boom on step %d", f.n)
	}
	return f.MockUCBackend.ApplyChange(ctx, ch)
}

// one outcome of an apply: the plan, how it is answered or failed, the Result, the error and the stdout. Every
// row runs at Parallelism 1 and 4. A plan of one table is a chain, so its steps run in plan order whatever the
// Parallelism is: the output is the one of the sequential run plus the intro line of several workers, and a
// failing step is deterministic. A plan of several tables (multiTable) is compared as sets: the Result, the
// calls and the step lines (their order is the order of completion).
type applyOutcome struct {
	name       string
	plan       []change.Change
	in         func() io.Reader // the stdin of the prompt; nil is empty input
	auto       bool             // AutoApprove
	failStep   int              // the step (1-based) the backend rejects, 0 = none
	cancelled  bool             // the context is canceled before Execute
	multiTable bool
	prompted   bool            // the prompt is shown (and answered)
	wantRes    executor.Result // without Failures and Elapsed
	wantIs     error           // the error is this one (the *ApplyError for failStep); nil = no error
	noIntro    bool            // no intro line even with several workers: the run stops before the first step
}

func reader(s string) func() io.Reader { return func() io.Reader { return strings.NewReader(s) } }

func steps(n int) []int {
	res := make([]int, n)
	for i := range res {
		res[i] = i + 1
	}
	return res
}

func addsOn(p change.TablePath, n int) []change.Change {
	plan := make([]change.Change, n)
	for i := range plan {
		plan[i] = addColOn(p, fmt.Sprintf("c%d", i+1))
	}
	return plan
}

func applyOutcomes() []applyOutcome {
	a := tablePathFixture()
	three := func() []change.Change { return addsOn(a, 3) }
	declinedPlan := []change.Change{addColChange(), dropTableChange()}
	declined := executor.Result{Total: 2, Skipped: 2, Aborted: executor.AbortDeclined}
	weird := []change.Change{}
	for _, n := range []string{"my.table", "we`ird", "таблица", "tbl-1 x"} {
		weird = append(weird, addColOn(change.TablePath{Catalog: "c.at", Schema: "схема", Name: n}, "x"))
	}
	return []applyOutcome{
		{name: "success: add, rename column, add", plan: []change.Change{addColChange(), renameColChange(), addColChange()},
			wantRes: executor.Result{Total: 3, Applied: 3, AppliedSteps: steps(3)}},
		{name: "success: rename table", plan: []change.Change{renameTableChange()}, wantRes: executor.Result{Total: 1, Applied: 1, AppliedSteps: steps(1)}},
		{name: "success: one change", plan: []change.Change{addColChange()}, auto: true, wantRes: executor.Result{Total: 1, Applied: 1, AppliedSteps: steps(1)}},
		{name: "success: two-digit totals", plan: addsOn(a, 12), auto: true, wantRes: executor.Result{Total: 12, Applied: 12, AppliedSteps: steps(12)}},
		{name: "success: destructive with auto approve", plan: []change.Change{dropColChange(), dropTableChange()}, auto: true,
			wantRes: executor.Result{Total: 2, Applied: 2, AppliedSteps: steps(2)}},
		{name: "success: destructive confirmed", plan: []change.Change{addColChange(), dropTableChange()}, in: reader(answerYes), prompted: true,
			wantRes: executor.Result{Total: 2, Applied: 2, AppliedSteps: steps(2)}},
		{name: "success: tables interleaved, plan order", multiTable: true, auto: true,
			plan:    []change.Change{addColOn(a, "c1"), addColOn(change.TablePath{Catalog: litProd, Schema: "gold", Name: "b"}, "c2"), addColOn(a, "c3")},
			wantRes: executor.Result{Total: 3, Applied: 3, AppliedSteps: steps(3)}},
		{name: "success: unusual table names verbatim", plan: weird, multiTable: true, auto: true, wantRes: executor.Result{Total: 4, Applied: 4, AppliedSteps: steps(4)}},
		{name: "empty plan: nil", plan: nil, auto: true},
		{name: "empty plan", plan: []change.Change{}, auto: true},
		{name: "fail on the first of three", plan: three(), auto: true, failStep: 1,
			wantRes: executor.Result{Total: 3, Skipped: 2}},
		{name: "fail on the second of three", plan: three(), auto: true, failStep: 2,
			wantRes: executor.Result{Total: 3, Applied: 1, Skipped: 1, AppliedSteps: []int{1}}},
		{name: "fail on the last of three", plan: three(), auto: true, failStep: 3,
			wantRes: executor.Result{Total: 3, Applied: 2, AppliedSteps: []int{1, 2}}},
		{name: "fail on the first of five", plan: addsOn(a, 5), auto: true, failStep: 1,
			wantRes: executor.Result{Total: 5, Skipped: 4}},
		{name: "fail after the confirmation", plan: []change.Change{addColChange(), dropColChange()}, in: reader(answerYes), prompted: true, failStep: 2,
			wantRes: executor.Result{Total: 2, Applied: 1, AppliedSteps: []int{1}}},
		{name: "declined: no", plan: declinedPlan, in: reader("no\n"), prompted: true, wantIs: executor.ErrCancelled, wantRes: declined},
		{name: "declined: empty line", plan: declinedPlan, in: reader("\n"), prompted: true, wantIs: executor.ErrCancelled, wantRes: declined},
		{name: "declined: no input", plan: declinedPlan, in: reader(""), prompted: true, wantIs: executor.ErrCancelled, wantRes: declined},
		{name: "declined: answer over the read limit is a refusal, not an input error", plan: declinedPlan, in: reader(strings.Repeat("a", 70*1024) + "\n"),
			prompted: true, wantIs: executor.ErrCancelled, wantRes: declined},
		{name: "read error of the prompt", plan: []change.Change{dropTableChange()}, in: func() io.Reader { return errReader{err: errors.New("boom")} }, prompted: true,
			wantIs: executor.ErrConfirmRead, wantRes: executor.Result{Total: 1, Skipped: 1, Aborted: executor.AbortInputError}},
		{name: "context canceled at once", plan: addsOn(a, 2), auto: true, cancelled: true, noIntro: true, wantIs: executor.ErrInterrupted,
			wantRes: executor.Result{Total: 2, Skipped: 2, Aborted: executor.AbortInterrupted}},
	}
}

// stepLines is what a run prints for the steps: applied lines, then the failed one.
func stepLines(tc applyOutcome, res executor.Result) []string {
	var lines []string
	for _, s := range res.AppliedSteps {
		lines = append(lines, appliedLine(s, len(tc.plan), tc.plan[s-1]))
	}
	if tc.failStep > 0 {
		ch := tc.plan[tc.failStep-1]
		lines = append(lines, fmt.Sprintf("  [%d/%d] failed in 0ms: %s - %s", tc.failStep, len(tc.plan), ch.ObjectName(), ch.Describe()))
	}
	return lines
}

func introLine(workers int) string {
	return fmt.Sprintf("Running up to %d steps at a time; each line is printed when its step finishes, so the order can differ from the plan.", workers)
}

func TestExecute_Outcomes(t *testing.T) {
	for _, tc := range applyOutcomes() {
		for _, parallelism := range []int{1, 4} {
			t.Run(fmt.Sprintf("%s/parallelism=%d", tc.name, parallelism), func(t *testing.T) {
				runOutcome(t, tc, parallelism)
			})
		}
	}
}

func runOutcome(t *testing.T, tc applyOutcome, parallelism int) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if tc.cancelled {
		cancel()
	}
	in := reader("")
	if tc.in != nil {
		in = tc.in
	}
	b := &failOnNthBackend{MockUCBackend: &backendtest.MockUCBackend{}, n: tc.failStep}
	var out bytes.Buffer
	res, err := executor.Execute(ctx, tc.plan, b, executor.ExecOpts{AutoApprove: tc.auto, Now: frozenNow, Parallelism: parallelism}, in(), &out)

	checkOutcomeResult(t, tc, res, err)
	checkOutcomeOutput(t, tc, res, parallelism, out.String())
	if tc.failStep > 0 {
		assert.NotContains(t, out.String(), "boom", "the reason is only in the returned error")
		assert.Equal(t, tc.failStep, b.attempts(), "fail-fast: the steps after the failed one are not attempted")
	}
	assert.Equal(t, res.Applied, len(b.RecordedCalls()))
}

// checkOutcomeOutput compares the stdout with the prompt, the intro line of several workers and the step lines:
// exactly for a plan of one table, as a set of lines for a plan of several tables at several workers.
func checkOutcomeOutput(t *testing.T, tc applyOutcome, res executor.Result, parallelism int, out string) {
	t.Helper()
	wantPrefix := ""
	if tc.prompted {
		wantPrefix = promptText + "\n"
	}
	if workers := executor.Workers(parallelism, len(tc.plan)); workers > 1 && !tc.noIntro && res.Aborted == "" && len(tc.plan) > 0 {
		wantPrefix += introLine(workers) + "\n"
	}
	lines := stepLines(tc, res)
	if tc.multiTable && parallelism > 1 {
		require.True(t, strings.HasPrefix(out, wantPrefix), "out=%q", out)
		rest := strings.TrimSuffix(strings.TrimPrefix(out, wantPrefix), "\n")
		assert.ElementsMatch(t, lines, strings.Split(rest, "\n"))
		return
	}
	want := wantPrefix
	for _, l := range lines {
		want += l + "\n"
	}
	assert.Equal(t, want, out)
}

// checkOutcomeResult checks the Result against the row and the invariants that hold in every applyOutcome:
// Applied == len(AppliedSteps), the steps ascend, Skipped = Total - Applied - len(Failures), the error is the
// *ApplyError of Failures[0], else ErrInterrupted, else nil; empty lists are nil.
func checkOutcomeResult(t *testing.T, tc applyOutcome, res executor.Result, err error) {
	t.Helper()
	failures := res.Failures
	res.Failures, res.Elapsed = nil, 0
	assert.Equal(t, tc.wantRes, res)
	assert.Equal(t, len(res.AppliedSteps), res.Applied)
	assert.Equal(t, res.Total-res.Applied-len(failures), res.Skipped)
	assert.True(t, res.AppliedSteps == nil || len(res.AppliedSteps) > 0, "no steps: nil, not empty")
	for i := 1; i < len(res.AppliedSteps); i++ {
		assert.Greater(t, res.AppliedSteps[i], res.AppliedSteps[i-1])
	}
	if tc.failStep == 0 {
		assert.Nil(t, failures, "no failure: nil, not an empty slice")
		if tc.wantIs == nil {
			assert.NoError(t, err)
		} else {
			assert.ErrorIs(t, err, tc.wantIs)
			if tc.wantIs == executor.ErrConfirmRead {
				assert.NotErrorIs(t, err, executor.ErrCancelled, "a failed read is not a cancel")
			}
		}
		return
	}
	var applyErr *executor.ApplyError
	require.ErrorAs(t, err, &applyErr)
	require.Len(t, failures, 1)
	assert.Equal(t, tc.failStep, failures[0].Step, "Step is 1-based")
	assert.Same(t, tc.plan[tc.failStep-1], failures[0].Change)
	assert.Same(t, failures[0].Change, applyErr.Change)
	assert.EqualError(t, failures[0].Err, fmt.Sprintf("boom on step %d", tc.failStep))
	assert.Equal(t, fmt.Sprintf("apply %q: boom on step %d", tc.plan[tc.failStep-1].Describe(), tc.failStep), err.Error(), "the --json error text")
	assert.Empty(t, res.Aborted, "a failed step is not an abort")
}
