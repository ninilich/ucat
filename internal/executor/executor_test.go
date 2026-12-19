package executor_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ninilich/ucat/internal/backend/backendtest"
	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/executor"
	"github.com/ninilich/ucat/internal/planner"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func tablePathFixture() change.TablePath {
	return change.TablePath{Catalog: litProd, Schema: litSilver, Name: "orders"}
}

func addColChange() change.Change {
	return &change.AddColumnChange{
		Base:   change.Base{Table: tablePathFixture()},
		Column: config.Column{Name: "col1", Type: typSTRING},
	}
}

func dropColChange() change.Change {
	return &change.DropColumnChange{
		Base:       change.Base{Table: tablePathFixture()},
		ColumnName: colOld,
	}
}

func dropTableChange() change.Change {
	return &change.DropTableChange{Base: change.Base{Table: tablePathFixture()}}
}

func renameTableChange() change.Change {
	old := change.TablePath{Catalog: "prod", Schema: "silver", Name: "old_orders"}
	return &change.RenameTableChange{OldPath: old, NewName: "orders"}
}

func renameColChange() change.Change {
	return &change.RenameColumnChange{
		Base:    change.Base{Table: tablePathFixture()},
		OldName: colOld,
		NewName: "new_col",
	}
}

// otherTable is a second table, so that the plans below have more than one chain.
func otherTable() change.TablePath {
	return change.TablePath{Catalog: litProd, Schema: litSilver, Name: "customers"}
}

// graphPlans are plans with and without destructive steps; a barrier stands in the middle, at the start,
// in front of the only step, or nowhere.
func graphPlans() map[string][]change.Change {
	a, c := tablePathFixture(), otherTable()
	return map[string][]change.Change{
		"no destructive":     {addColOn(a, "x"), renameColChange(), addColOn(c, "y"), addColOn(a, "z")},
		"barrier in middle":  {addColOn(a, "x"), addColOn(c, "y"), dropColChange(), addColOn(c, "z"), dropTableChange()},
		"barrier at start":   {dropColChange(), addColOn(c, "y"), dropTableChange()},
		"only destructive":   {dropTableChange()},
		"two destructive":    {addColOn(c, "y"), dropColChange(), dropColOn(c)},
		"single non-destr":   {addColOn(a, "x")},
		"rename then column": {renameTableChange(), addColOn(a, "x"), dropColChange()},
	}
}

func dropColOn(t change.TablePath) change.Change {
	return &change.DropColumnChange{Base: change.Base{Table: t}, ColumnName: colOld}
}

// planLines is the stdout the executor prints for plan applied in full on a frozen clock.
func planLines(plan []change.Change) string {
	var sb strings.Builder
	for i, ch := range plan {
		sb.WriteString(appliedLine(i+1, len(plan), ch) + "\n")
	}
	return sb.String()
}

// The graph changes nothing at one worker: backend calls in the order of the plan, the same lines "[i/N]"
// (no line and no number for the barrier, N without it), whether Execute or ExecuteGraph is used.
func TestExecute_Graph_PlanOrderAndOutput(t *testing.T) {
	for name, plan := range graphPlans() {
		t.Run(name, func(t *testing.T) {
			var want []string
			for _, ch := range plan {
				want = append(want, ch.Describe())
			}
			runs := map[string]func(*backendtest.MockUCBackend, *bytes.Buffer) (executor.Result, error){
				"Execute": func(b *backendtest.MockUCBackend, out *bytes.Buffer) (executor.Result, error) {
					return executor.Execute(context.Background(), plan, b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), out)
				},
				"ExecuteGraph": func(b *backendtest.MockUCBackend, out *bytes.Buffer) (executor.Result, error) {
					return executor.ExecuteGraph(context.Background(), planner.BuildGraph(plan), b, executor.ExecOpts{AutoApprove: true, Now: frozenNow}, strings.NewReader(""), out)
				},
				"Parallelism 0": func(b *backendtest.MockUCBackend, out *bytes.Buffer) (executor.Result, error) {
					return executor.Execute(context.Background(), plan, b, executor.ExecOpts{AutoApprove: true, Now: frozenNow, Parallelism: 0}, strings.NewReader(""), out)
				},
				"Parallelism 1": func(b *backendtest.MockUCBackend, out *bytes.Buffer) (executor.Result, error) {
					return executor.Execute(context.Background(), plan, b, executor.ExecOpts{AutoApprove: true, Now: frozenNow, Parallelism: 1}, strings.NewReader(""), out)
				},
			}
			for run, f := range runs {
				b := &backendtest.MockUCBackend{}
				var out bytes.Buffer
				res, err := f(b, &out)
				require.NoError(t, err, run)
				var got []string
				for _, c := range b.RecordedCalls() {
					got = append(got, c.Describe)
				}
				assert.Equal(t, want, got, "%s: calls in plan order", run)
				assert.Equal(t, planLines(plan), out.String(), "%s: stdout", run)
				assert.Equal(t, len(plan), res.Total, run)
				assert.Equal(t, len(plan), res.Applied, run)
				assert.Zero(t, res.Skipped, run)
				assert.Empty(t, res.Failures, run)
				wantSteps := make([]int, len(plan))
				for i := range wantSteps {
					wantSteps[i] = i + 1
				}
				assert.Equal(t, wantSteps, res.AppliedSteps, run)
			}
			checkParallelMatchesSequential(t, plan)
		})
	}
}

// With three workers and no failure the result is the same as with one: the same steps applied, no failure,
// every step line there (in the order of completion, so compared as a set), every call made. A plan of one step
// has one worker whatever the Parallelism is: its output is the one of the sequential run, without the intro line.
func checkParallelMatchesSequential(t *testing.T, plan []change.Change) {
	t.Helper()
	seq := &backendtest.MockUCBackend{}
	var seqOut bytes.Buffer
	seqRes, err := executor.Execute(context.Background(), plan, seq, executor.ExecOpts{AutoApprove: true, Now: frozenNow, Parallelism: 1}, strings.NewReader(""), &seqOut)
	require.NoError(t, err)

	par := &backendtest.MockUCBackend{}
	var parOut bytes.Buffer
	parRes, err := executor.Execute(context.Background(), plan, par, executor.ExecOpts{AutoApprove: true, Now: frozenNow, Parallelism: 3}, strings.NewReader(""), &parOut)
	require.NoError(t, err)

	seqRes.Elapsed, parRes.Elapsed = 0, 0
	assert.Equal(t, seqRes, parRes, "same Result")
	describes := func(b *backendtest.MockUCBackend) []string {
		var got []string
		for _, c := range b.RecordedCalls() {
			got = append(got, c.Table+" "+c.Describe)
		}
		return got
	}
	assert.ElementsMatch(t, describes(seq), describes(par), "same calls")

	parLines := strings.Split(strings.TrimSuffix(parOut.String(), "\n"), "\n")
	if len(plan) == 1 {
		assert.Equal(t, seqOut.String(), parOut.String(), "one step: one worker, the sequential output")
		return
	}
	intro := fmt.Sprintf("Running up to %d steps at a time; each line is printed when its step finishes, so the order can differ from the plan.", min(3, len(plan)))
	require.NotEmpty(t, parLines)
	assert.Equal(t, intro, parLines[0])
	assert.ElementsMatch(t, strings.Split(strings.TrimSuffix(seqOut.String(), "\n"), "\n"), parLines[1:], "the same step lines")
}

// Workers is the number of steps that run at the same time: at least 1, at most the number of steps.
func TestWorkers(t *testing.T) {
	for _, tc := range []struct{ parallelism, steps, want int }{
		{0, 5, 1}, {-3, 5, 1}, {1, 5, 1}, {4, 5, 4}, {5, 5, 5}, {8, 3, 3}, {4, 0, 1}, {1000000, 2, 2},
	} {
		assert.Equal(t, tc.want, executor.Workers(tc.parallelism, tc.steps), "Workers(%d, %d)", tc.parallelism, tc.steps)
	}
}

// An empty graph and a nil plan: the zero result, no output, no clock read.
func TestExecute_Graph_EmptyGraph_NoClock(t *testing.T) {
	clock := &countingClock{}
	var out bytes.Buffer
	res, err := executor.ExecuteGraph(context.Background(), planner.Graph{}, &backendtest.MockUCBackend{}, executor.ExecOpts{Now: clock.Now}, strings.NewReader(""), &out)
	require.NoError(t, err)
	assert.Equal(t, executor.Result{}, res)
	assert.Empty(t, out.String())
	assert.Zero(t, clock.calls)
}

// A graph that breaks the rules is a programming error: a panic with a clear message before anything runs
// (no backend call, no prompt, no clock read).
func TestExecute_Graph_InvalidGraphPanics(t *testing.T) {
	plan := []change.Change{addColChange(), addColChange()}
	for name, tc := range map[string]struct {
		g    planner.Graph
		want string
	}{
		"dep on itself":         {planner.Graph{Steps: plan, Nodes: []planner.Node{{Step: 1}, {Step: 2, Deps: []int{1}}}}, "node 1 depends on node 1"},
		"dep on a higher index": {planner.Graph{Steps: plan, Nodes: []planner.Node{{Step: 1, Deps: []int{1}}, {Step: 2}}}, "node 0 depends on node 1"},
		"negative dep":          {planner.Graph{Steps: plan, Nodes: []planner.Node{{Step: 1}, {Step: 2, Deps: []int{-1}}}}, "node 1 depends on node -1"},
		"steps out of order":    {planner.Graph{Steps: plan, Nodes: []planner.Node{{Step: 2}, {Step: 1}}}, "node 0 is step 2, want step 1"},
		"step number skipped":   {planner.Graph{Steps: plan, Nodes: []planner.Node{{Step: 1}, {Step: 3}}}, "node 1 is step 3, want step 2"},
		"too few steps":         {planner.Graph{Steps: plan, Nodes: []planner.Node{{Step: 1}}}, "1 steps in the nodes, 2 changes"},
		"too many steps":        {planner.Graph{Steps: plan[:1], Nodes: []planner.Node{{Step: 1}, {Step: 2}}}, "2 steps in the nodes, 1 changes"},
		"no nodes":              {planner.Graph{Steps: plan}, "0 steps in the nodes, 2 changes"},
	} {
		t.Run(name, func(t *testing.T) {
			b := &backendtest.MockUCBackend{}
			clock := &countingClock{}
			var out bytes.Buffer
			defer func() {
				r := recover()
				require.NotNil(t, r, "must panic")
				assert.Contains(t, fmt.Sprint(r), "invalid graph")
				assert.Contains(t, fmt.Sprint(r), tc.want)
				assert.Empty(t, b.RecordedCalls())
				assert.Empty(t, out.String())
				assert.Zero(t, clock.calls)
			}()
			_, _ = executor.ExecuteGraph(context.Background(), tc.g, b, executor.ExecOpts{Now: clock.Now}, strings.NewReader(""), &out)
		})
	}
}
