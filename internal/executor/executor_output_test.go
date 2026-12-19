package executor_test

// executor_output_test.go covers: apply output has "[i/N] applied: <table> - <Describe()>".

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/executor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func addColOn(p change.TablePath, col string) change.Change {
	return &change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: col, Type: typSTRING}}
}

func appliedLine(i, n int, ch change.Change) string {
	return fmt.Sprintf("  [%d/%d] applied in 0ms: %s - %s", i, n, ch.ObjectName(), ch.Describe())
}

func appliedLines(out string) []string {
	var res []string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "applied in ") {
			res = append(res, l)
		}
	}
	return res
}

func TestExecute_Output_InterleavedTables_PlanOrder(t *testing.T) {
	a := change.TablePath{Catalog: litProd, Schema: litSilver, Name: "a"}
	bt := change.TablePath{Catalog: "prod", Schema: "gold", Name: "b"}
	plan := []change.Change{addColOn(a, "c1"), addColOn(bt, "c2"), addColOn(a, "c3")}

	b := &backendtest.MockUCBackend{}
	var out bytes.Buffer
	_, err := executor.Execute(context.Background(), plan, b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), &out)
	require.NoError(t, err)

	lines := appliedLines(out.String())
	require.Len(t, lines, 3)
	for i, ch := range plan {
		assert.Equal(t, appliedLine(i+1, 3, ch), lines[i])
	}
	assert.Contains(t, lines[0], "`prod`.`silver`.`a`")
	assert.Contains(t, lines[1], "`prod`.`gold`.`b`")
	assert.Contains(t, lines[2], "`prod`.`silver`.`a`")

	calls := b.RecordedCalls()
	require.Len(t, calls, 3)
	for i, ch := range plan {
		assert.Equal(t, ch.Describe(), calls[i].Describe, "execution order must equal plan order")
	}
}

func TestExecute_Output_SingleChange(t *testing.T) {
	plan := []change.Change{addColChange()}
	var out bytes.Buffer
	_, err := executor.Execute(context.Background(), plan, &backendtest.MockUCBackend{}, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), &out)
	require.NoError(t, err)
	assert.Contains(t, out.String(), appliedLine(1, 1, plan[0])+"\n")
}

func TestExecute_Output_TwoDigitTotals(t *testing.T) {
	p := tablePathFixture()
	var plan []change.Change
	for i := 0; i < 12; i++ {
		plan = append(plan, addColOn(p, fmt.Sprintf("c%d", i)))
	}
	var out bytes.Buffer
	_, err := executor.Execute(context.Background(), plan, &backendtest.MockUCBackend{}, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), &out)
	require.NoError(t, err)

	lines := appliedLines(out.String())
	require.Len(t, lines, 12)
	for i, ch := range plan {
		assert.Equal(t, appliedLine(i+1, 12, ch), lines[i])
	}
	assert.Contains(t, lines[9], "[10/12]")
	assert.Contains(t, lines[11], "[12/12]")
}

func TestExecute_Output_FailureOnSecondOfThree(t *testing.T) {
	p := tablePathFixture()
	plan := []change.Change{addColOn(p, "c1"), addColOn(p, "c2"), addColOn(p, "c3")}
	b := &failOnNthBackend{MockUCBackend: &backendtest.MockUCBackend{}, n: 2}

	var out bytes.Buffer
	_, err := executor.Execute(context.Background(), plan, b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), &out)
	require.Error(t, err)

	lines := appliedLines(out.String())
	require.Len(t, lines, 1, "only the first change is reported as applied; got: %q", out.String())
	assert.Equal(t, appliedLine(1, 3, plan[0]), lines[0])
	// the failed change is named on out, the reason is only in the returned error
	assert.Contains(t, out.String(), "  [2/3] failed in 0ms: "+plan[1].ObjectName()+" - "+plan[1].Describe()+"\n")
	assert.NotContains(t, out.String(), "boom")
	assert.NotContains(t, out.String(), "[3/3]")
	assert.Less(t, strings.Index(out.String(), "[1/3]"), strings.Index(out.String(), "[2/3] failed"))
	var applyErr *executor.ApplyError
	require.ErrorAs(t, err, &applyErr)
	assert.Same(t, plan[1], applyErr.Change)
	assert.EqualError(t, applyErr.Err, "boom on step 2")
	assert.Equal(t, fmt.Sprintf("apply %q: boom on step 2", plan[1].Describe()), err.Error(), "the --json error text")
	assert.Len(t, b.RecordedCalls(), 1)
}

// The ApplyError keeps the cause of the backend: errors.Is finds it through Unwrap.
func TestExecute_ApplyError_UnwrapsToBackendError(t *testing.T) {
	cause := errors.New("warehouse unavailable")
	b := &backendtest.MockUCBackend{}
	b.SetApplyError(cause)
	_, err := executor.Execute(context.Background(), []change.Change{addColChange()}, b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), &bytes.Buffer{})
	require.ErrorIs(t, err, cause)
	var applyErr *executor.ApplyError
	require.ErrorAs(t, err, &applyErr)
	assert.Equal(t, cause, errors.Unwrap(applyErr))
}

func TestExecute_Output_FailureOnFirst_NoAppliedLines(t *testing.T) {
	plan := []change.Change{addColChange(), addColChange()}
	b := &failOnNthBackend{MockUCBackend: &backendtest.MockUCBackend{}, n: 1}
	var out bytes.Buffer
	_, err := executor.Execute(context.Background(), plan, b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), &out)
	require.Error(t, err)
	assert.Empty(t, appliedLines(out.String()))
	assert.Contains(t, out.String(), "[1/2] failed in 0ms: ")
}

func TestExecute_Output_UnusualTableNames_Verbatim(t *testing.T) {
	names := []string{"my.table", "we`ird", "таблица", "tbl-1 x"}
	var plan []change.Change
	for _, n := range names {
		plan = append(plan, addColOn(change.TablePath{Catalog: "c.at", Schema: "схема", Name: n}, "x"))
	}
	var out bytes.Buffer
	_, err := executor.Execute(context.Background(), plan, &backendtest.MockUCBackend{}, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), &out)
	require.NoError(t, err)

	lines := appliedLines(out.String())
	require.Len(t, lines, len(plan))
	for i, ch := range plan {
		assert.Equal(t, appliedLine(i+1, len(plan), ch), lines[i])
	}
}

func TestExecute_Output_EmptyPlan(t *testing.T) {
	var out bytes.Buffer
	_, err := executor.Execute(context.Background(), nil, &backendtest.MockUCBackend{}, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), &out)
	require.NoError(t, err)
	assert.Empty(t, out.String())
}

// With more than one worker one intro line says that the lines come in the order of completion; its number
// is the real number of workers, min(Parallelism, steps). With one worker (Parallelism 0 or 1, or a plan of
// one step) there is no such line. After the confirmation prompt, never before it; a declined prompt prints
// none.
func TestExecute_Output_ParallelIntroLine(t *testing.T) {
	const introPrefix = "Running up to "
	intro := func(w int) string {
		return fmt.Sprintf("%s%d steps at a time; each line is printed when its step finishes, so the order can differ from the plan.", introPrefix, w)
	}
	for name, tc := range map[string]struct {
		steps, parallelism, workers int
	}{
		"parallelism 0":           {3, 0, 1},
		"parallelism 1":           {3, 1, 1},
		"parallelism 2":           {4, 2, 2},
		"more than steps":         {3, 8, 3},
		"one step, parallelism 8": {1, 8, 1},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			_, err := executor.Execute(context.Background(), indepPlan(tc.steps), &backendtest.MockUCBackend{},
				executor.ExecOpts{AutoApprove: true, Now: frozenNow, Parallelism: tc.parallelism}, strings.NewReader(""), &out)
			require.NoError(t, err)
			text := out.String()
			if tc.workers == 1 {
				assert.NotContains(t, text, introPrefix)
				assert.Equal(t, tc.steps, strings.Count(text, "applied in 0ms"))
				return
			}
			assert.Equal(t, 1, strings.Count(text, introPrefix), "exactly one intro line")
			assert.True(t, strings.HasPrefix(text, intro(tc.workers)+"\n"), "the intro comes first: %q", text)
		})
	}

	plan := []change.Change{addColOn(tablePathFixture(), "x"), addColOn(otherTable(), "y"), dropColOn(otherTable())}
	t.Run("after the prompt", func(t *testing.T) {
		var out bytes.Buffer
		_, err := executor.Execute(context.Background(), plan, &backendtest.MockUCBackend{},
			executor.ExecOpts{Now: frozenNow, Parallelism: 2}, strings.NewReader(answerYes), &out)
		require.NoError(t, err)
		text := out.String()
		prompt, first, line := strings.Index(text, "Type 'yes' to confirm"), strings.Index(text, introPrefix), strings.Index(text, "  [")
		assert.True(t, prompt >= 0 && prompt < first && first < line, "prompt, intro, step lines: %q", text)
	})
	t.Run("declined prompt", func(t *testing.T) {
		var out bytes.Buffer
		_, err := executor.Execute(context.Background(), plan, &backendtest.MockUCBackend{},
			executor.ExecOpts{Now: frozenNow, Parallelism: 2}, strings.NewReader("no\n"), &out)
		require.Error(t, err)
		assert.NotContains(t, out.String(), introPrefix)
	})
}
