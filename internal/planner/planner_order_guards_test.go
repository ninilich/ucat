package planner_test

import (
	"math/rand"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ninilich/ucat/internal/change"
	"github.com/ninilich/ucat/internal/config"
	"github.com/ninilich/ucat/internal/planner"
)

// --- orderGroup guards ---

func TestOrderGroup_allKinds(t *testing.T) {
	for ct := change.Kind(0); ct < change.KindCount; ct++ {
		assert.NotPanics(t, func() {
			g := planner.OrderGroup(ct)
			assert.GreaterOrEqual(t, g, 0, "type %d", ct)
			assert.LessOrEqual(t, g, 4, "type %d", ct)
		}, "type %d", ct)
	}
}

func TestOrderGroup_unknownPanics(t *testing.T) {
	assert.Panics(t, func() { planner.OrderGroup(change.KindCount) })
	assert.Panics(t, func() { planner.OrderGroup(change.KindCount + 1) })
	assert.Panics(t, func() { planner.OrderGroup(change.Kind(-1)) })
}

func TestOrderGroup_exactGroups(t *testing.T) {
	want := map[change.Kind]int{
		change.CreateTable:        0,
		change.RenameTable:        0,
		change.SetTBLProperties:   1,
		change.UnsetTBLProperties: 1,
		change.AddColumn:          2,
		change.AlterColumn:        2,
		change.RenameColumn:       2,
		change.AlterClustering:    2,
		change.AlterTableComment:  2,
		change.DropTable:          3,
		change.DropColumn:         4,
	}
	require.Len(t, want, int(change.KindCount), "every Kind must be pinned")
	for ct, g := range want {
		assert.Equal(t, g, planner.OrderGroup(ct), "type %d", ct)
	}
}

// inGroup returns the changes of planner group g in their order in changes.
func inGroup(changes []change.Change, g int) []change.Change {
	var out []change.Change
	for _, c := range changes {
		if planner.OrderGroup(c.Type()) == g {
			out = append(out, c)
		}
	}
	return out
}

// indexOfChange is the position of the very change target (by identity) in changes, or -1.
func indexOfChange(changes []change.Change, target change.Change) int {
	for k, c := range changes {
		if c == target {
			return k
		}
	}
	return -1
}

func TestPlan_allTypesShuffled_stableGroupOrder(t *testing.T) {
	p := testPath
	rename := &change.RenameTableChange{OldPath: p, NewName: "n"}
	base := []change.Change{
		&change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: "x", Type: typINT}},
		&change.DropColumnChange{Base: change.Base{Table: p}, ColumnName: "x"},
		&change.AlterColumnChange{Base: change.Base{Table: p}, ColumnName: "x", Kind: change.AlterType, OldValue: typINT, NewValue: typBIGINT},
		&change.RenameColumnChange{Base: change.Base{Table: p}, OldName: "a", NewName: "b"},
		rename,
		&change.SetTBLPropertiesChange{Base: change.Base{Table: p}, Properties: map[string]string{"k": "v"}},
		&change.UnsetTBLPropertiesChange{Base: change.Base{Table: p}, Keys: []string{"k"}},
		&change.AlterClusteringChange{Base: change.Base{Table: p}, Clustering: &config.Clustering{Auto: true}},
		&change.AlterTableCommentChange{Base: change.Base{Table: p}, Comment: "c"},
		&change.DropTableChange{Base: change.Base{Table: p}},
		&change.CreateTableChange{Base: change.Base{Table: p}, Def: config.Table{Name: litTbl}},
	}
	require.Len(t, base, int(change.KindCount), "fixture must cover every Kind")

	rng := rand.New(rand.NewSource(6))
	for i := 0; i < 30; i++ {
		in := append([]change.Change{}, base...)
		rng.Shuffle(len(in), func(a, b int) { in[a], in[b] = in[b], in[a] })

		result := planner.Plan(in)
		require.Len(t, result, len(in))

		prev := 0
		for _, c := range result {
			g := planner.OrderGroup(c.Type())
			assert.GreaterOrEqual(t, g, prev, "groups must be non-decreasing: %v", typesOf(result))
			prev = g
		}
		// SliceStable: changes of the same group keep their input relative order.
		for g := 0; g <= 4; g++ {
			wantSeq, gotSeq := inGroup(in, g), inGroup(result, g)
			require.Len(t, gotSeq, len(wantSeq))
			for k := range wantSeq {
				assert.Same(t, wantSeq[k], gotSeq[k], "group %d must keep input order", g)
			}
		}
		// RenameTable precedes every non-group-0 change.
		renameAt := indexOfChange(result, rename)
		for k, c := range result {
			if planner.OrderGroup(c.Type()) > 0 {
				assert.Less(t, renameAt, k)
			}
		}
	}
}

// Barrier guard: after Plan every destructive step stands after every non-destructive one, so the barrier
// (placed before the first destructive step) waits for all non-drops. Mutation caught: a drop group
// ordered before an add/alter/create group in OrderGroup, or Plan not sorting destructive steps last.
func TestPlan_DestructiveAfterAllNonDestructive_BarrierWaitsForAll(t *testing.T) {
	plan0 := graphKindsPlan()
	rng := rand.New(rand.NewSource(99))
	for i := 0; i < 40; i++ {
		in := append([]change.Change{}, plan0...)
		rng.Shuffle(len(in), func(a, b int) { in[a], in[b] = in[b], in[a] })
		plan := planner.Plan(in)

		lastNonDestructive, firstDestructive := -1, len(plan)
		for k, ch := range plan {
			if ch.IsDestructive() {
				firstDestructive = min(firstDestructive, k)
			} else {
				lastNonDestructive = k
			}
		}
		require.Less(t, lastNonDestructive, firstDestructive, "a non-destructive step stands after a drop: %v", typesOf(plan))

		g := planner.BuildGraph(plan)
		nodeOf := map[int]int{}
		var bar []int
		for k, n := range g.Nodes {
			if n.Step == 0 {
				bar = append(bar, k)
			} else {
				nodeOf[n.Step] = k
			}
		}
		require.Len(t, bar, 1)
		for k, ch := range plan {
			if !ch.IsDestructive() {
				assert.Less(t, nodeOf[k+1], bar[0], "every non-destructive step is before the barrier")
				assert.Contains(t, g.Nodes[bar[0]].Deps, nodeOf[k+1], "the barrier waits for step %d", k+1)
			}
		}
	}
}

// --- BuildGraph ---

// graphKindsPlan has every Kind: table A (testPath) gets all but the renames, B is renamed old -> new and
// has more changes under the new name, C is only dropped, so there are three chains and drops in the middle.
func graphKindsPlan() []change.Change {
	a := testPath
	oldB := change.TablePath{Catalog: litCat, Schema: litSch, Name: litOld}
	b := change.TablePath{Catalog: litCat, Schema: litSch, Name: litNew}
	c := change.TablePath{Catalog: litCat, Schema: litSch, Name: "gone"}
	plan := []change.Change{
		&change.CreateTableChange{Base: change.Base{Table: a}, Def: config.Table{Name: litTbl}},
		&change.SetTBLPropertiesChange{Base: change.Base{Table: a}, Properties: map[string]string{"k": "v"}},
		&change.UnsetTBLPropertiesChange{Base: change.Base{Table: a}, Keys: []string{"k"}},
		&change.AddColumnChange{Base: change.Base{Table: a}, Column: config.Column{Name: "x", Type: typINT}},
		&change.AlterColumnChange{Base: change.Base{Table: a}, ColumnName: "x", Kind: change.AlterType, OldValue: typINT, NewValue: typBIGINT},
		&change.RenameColumnChange{Base: change.Base{Table: a}, OldName: "a", NewName: "b"},
		&change.AlterClusteringChange{Base: change.Base{Table: a}, Clustering: &config.Clustering{Auto: true}},
		&change.AlterTableCommentChange{Base: change.Base{Table: a}, Comment: "c"},
		&change.DropColumnChange{Base: change.Base{Table: a}, ColumnName: "x"},
		&change.RenameTableChange{OldPath: oldB, NewName: litNew},
		&change.AddColumnChange{Base: change.Base{Table: b}, Column: config.Column{Name: "y", Type: typINT}},
		&change.DropColumnChange{Base: change.Base{Table: b}, ColumnName: "z"},
		&change.DropTableChange{Base: change.Base{Table: c}},
		&change.DropTableChange{Base: change.Base{Table: a}},
	}
	return plan
}

// smallestReadyOrder is an independent model of the executor: repeatedly take the ready node (all deps
// done) with the smallest index and return the step numbers of the nodes taken (barriers skipped).
func smallestReadyOrder(g planner.Graph) []int {
	done := make([]bool, len(g.Nodes))
	var steps []int
	for taken := 0; taken < len(g.Nodes); taken++ {
		pick := -1
		for i, n := range g.Nodes {
			if done[i] || !allDone(done, n.Deps) {
				continue
			}
			pick = i
			break
		}
		if pick < 0 {
			return nil // deadlock: a cycle or a dependency on a missing node
		}
		done[pick] = true
		if s := g.Nodes[pick].Step; s > 0 {
			steps = append(steps, s)
		}
	}
	return steps
}

func allDone(done []bool, deps []int) bool {
	for _, d := range deps {
		if !done[d] {
			return false
		}
	}
	return true
}

// assertGraphShape checks every rule of BuildGraph against an independent computation from plan.
func assertGraphShape(t *testing.T, plan []change.Change, g planner.Graph) {
	t.Helper()
	require.Len(t, g.Steps, len(plan))
	for i := range plan {
		assert.Same(t, plan[i], g.Steps[i], "steps keep the plan order and identity")
	}
	nodeOfStep := map[int]int{}
	var barriers []int
	for i, n := range g.Nodes {
		for _, d := range n.Deps {
			assert.Less(t, d, i, "a dependency points to a lower index")
		}
		if n.Step == 0 {
			barriers = append(barriers, i)
			continue
		}
		assert.Equal(t, len(nodeOfStep)+1, n.Step, "steps are numbered 1..N in node order")
		nodeOfStep[n.Step] = i
	}
	require.Len(t, nodeOfStep, len(plan))
	assertBarrier(t, plan, g, nodeOfStep, barriers)
	assertChains(t, plan, g, nodeOfStep, barriers)

	wantOrder := make([]int, len(plan))
	for i := range wantOrder {
		wantOrder[i] = i + 1
	}
	assert.Equal(t, wantOrder, smallestReadyOrder(g), "the smallest ready node first runs the plan in its order")
}

// assertBarrier: none without a destructive step, else one right before the first of them that waits for
// every node before it.
func assertBarrier(t *testing.T, plan []change.Change, g planner.Graph, nodeOfStep map[int]int, barriers []int) {
	t.Helper()
	first := -1
	for i, ch := range plan {
		if ch.IsDestructive() {
			first = i
			break
		}
	}
	if first < 0 {
		assert.Empty(t, barriers, "no destructive step: no barrier")
		assert.Len(t, g.Nodes, len(plan))
		return
	}
	require.Len(t, barriers, 1, "one barrier for a plan with destructive steps")
	bar := barriers[0]
	assert.Equal(t, nodeOfStep[first+1]-1, bar, "the barrier stands right before the first destructive step")
	wantDeps := make([]int, bar)
	for i := range wantDeps {
		wantDeps[i] = i
	}
	assert.ElementsMatch(t, wantDeps, g.Nodes[bar].Deps, "the barrier waits for everything before it")
}

// assertChains: a step depends exactly on the previous step of its table, plus the barrier when destructive.
func assertChains(t *testing.T, plan []change.Change, g planner.Graph, nodeOfStep map[int]int, barriers []int) {
	t.Helper()
	for i, ch := range plan {
		deps := g.Nodes[nodeOfStep[i+1]].Deps
		want := map[int]bool{}
		for j := i - 1; j >= 0; j-- {
			if plan[j].GroupKey() == ch.GroupKey() {
				want[nodeOfStep[j+1]] = true
				break
			}
		}
		if ch.IsDestructive() {
			want[barriers[0]] = true
		}
		got := map[int]bool{}
		for _, d := range deps {
			got[d] = true
		}
		assert.Len(t, deps, len(got), "no duplicate deps, step %d", i+1)
		assert.Equal(t, want, got, "deps of step %d (%s)", i+1, ch.Describe())
	}
}

func TestBuildGraph_allKindsShuffled_PlanOrderAndShape(t *testing.T) {
	base := graphKindsPlan()
	seen := map[change.Kind]bool{}
	for _, ch := range base {
		seen[ch.Type()] = true
	}
	require.Len(t, seen, int(change.KindCount), "the fixture must cover every Kind")

	nonDestructive := []change.Change{}
	for _, ch := range base {
		if !ch.IsDestructive() {
			nonDestructive = append(nonDestructive, ch)
		}
	}
	rng := rand.New(rand.NewSource(13))
	for i := 0; i < 60; i++ {
		in := append([]change.Change{}, base...)
		rng.Shuffle(len(in), func(a, b int) { in[a], in[b] = in[b], in[a] })
		snapshot := append([]change.Change{}, in...)

		sorted := planner.Plan(in)
		assertGraphShape(t, sorted, planner.BuildGraph(sorted))
		assertEveryReadyOrderIsValid(t, sorted, rng)
		// Any order of steps works the same way: the graph does not need a sorted plan.
		assertGraphShape(t, snapshot, planner.BuildGraph(snapshot))
		assert.Equal(t, snapshot, in, "the input is not changed")

		clean := planner.Plan(append([]change.Change{}, nonDestructive...))
		assertGraphShape(t, clean, planner.BuildGraph(clean))
		assertEveryReadyOrderIsValid(t, clean, rng)
	}
}

// assertEveryReadyOrderIsValid is the safety of a parallel executor in miniature: it runs the graph of plan
// many times, each time picking a random node among the ready ones (what a scheduler with several workers
// may do), and checks every such order: the steps of one table in plan order, no destructive step before a
// non-destructive one, every step after the nodes it depends on.
func assertEveryReadyOrderIsValid(t *testing.T, plan []change.Change, rng *rand.Rand) {
	t.Helper()
	g := planner.BuildGraph(plan)
	for run := 0; run < 50; run++ {
		order := randomReadyOrder(t, g, rng)
		require.Len(t, order, len(plan), "every step runs")
		lastOfTable := map[string]int{}
		seenDestructive := false
		for _, step := range order {
			ch := plan[step-1]
			assert.Greater(t, step, lastOfTable[ch.GroupKey()], "the steps of %s run in plan order", ch.GroupKey())
			lastOfTable[ch.GroupKey()] = step
			if ch.IsDestructive() {
				seenDestructive = true
			} else {
				assert.False(t, seenDestructive, "step %d is not destructive but runs after a destructive one", step)
			}
		}
	}
}

// randomReadyOrder runs g by picking a random ready node each time and returns the numbers of the steps in the
// order they ran; a node that runs before one of its dependencies fails the test.
func randomReadyOrder(t *testing.T, g planner.Graph, rng *rand.Rand) []int {
	t.Helper()
	remaining := make([]int, len(g.Nodes))
	dependents := make([][]int, len(g.Nodes))
	var ready []int
	for i, n := range g.Nodes {
		remaining[i] = len(n.Deps)
		for _, d := range n.Deps {
			dependents[d] = append(dependents[d], i)
		}
		if remaining[i] == 0 {
			ready = append(ready, i)
		}
	}
	var order []int
	done := map[int]bool{}
	for len(ready) > 0 {
		k := rng.Intn(len(ready))
		i := ready[k]
		ready = append(ready[:k], ready[k+1:]...)
		for _, d := range g.Nodes[i].Deps {
			require.True(t, done[d], "node %d ran before its dependency %d", i, d)
		}
		done[i] = true
		if g.Nodes[i].Step != 0 {
			order = append(order, g.Nodes[i].Step)
		}
		for _, d := range dependents[i] {
			if remaining[d]--; remaining[d] == 0 {
				ready = append(ready, d)
			}
		}
	}
	return order
}

func TestBuildGraph_BarrierPositionsAndChains(t *testing.T) {
	assert.Empty(t, planner.BuildGraph(nil).Nodes)
	assert.Empty(t, planner.BuildGraph(nil).Steps)
	assert.Empty(t, planner.BuildGraph([]change.Change{}).Nodes)

	p := testPath
	add := func(name string) change.Change {
		return &change.AddColumnChange{Base: change.Base{Table: p}, Column: config.Column{Name: name, Type: typINT}}
	}
	drop := &change.DropColumnChange{Base: change.Base{Table: p}, ColumnName: "d"}
	other := &change.AddColumnChange{Base: change.Base{Table: change.TablePath{Catalog: litCat, Schema: litSch, Name: litOther}}, Column: config.Column{Name: "o", Type: typINT}}

	// A destructive step first: the barrier is node 0 with no deps, the drop depends on it.
	g := planner.BuildGraph([]change.Change{drop, add("a")})
	assert.Equal(t, []planner.Node{{Step: 0}, {Step: 1, Deps: []int{0}}, {Step: 2, Deps: []int{1}}}, g.Nodes)

	// Two tables, the drop in the middle: other is not chained to the table of the drop and has no barrier.
	g = planner.BuildGraph([]change.Change{add("a"), other, drop, add("b")})
	assert.Equal(t, []planner.Node{
		{Step: 1}, {Step: 2}, {Step: 0, Deps: []int{0, 1}},
		{Step: 3, Deps: []int{0, 2}}, {Step: 4, Deps: []int{3}},
	}, g.Nodes)

	// No destructive step: pure chains, no barrier.
	g = planner.BuildGraph([]change.Change{add("a"), other, add("b")})
	assert.Equal(t, []planner.Node{{Step: 1}, {Step: 2}, {Step: 3, Deps: []int{0}}}, g.Nodes)

	// Rename keyed by the new name: the steps on the new name chain to the rename, not to the old name.
	oldP := change.TablePath{Catalog: litCat, Schema: litSch, Name: "was"}
	ren := &change.RenameTableChange{OldPath: oldP, NewName: litOther}
	g = planner.BuildGraph([]change.Change{ren, other})
	assert.Equal(t, []planner.Node{{Step: 1}, {Step: 2, Deps: []int{0}}}, g.Nodes)

	// A rename and the later steps of the renamed table (any kind, a drop too) form one chain: each step
	// depends on the previous one. Mutation caught: the rename keyed by the old name (chain breaks).
	newP := change.TablePath{Catalog: litCat, Schema: litSch, Name: litNew}
	ren2 := &change.RenameTableChange{OldPath: oldP, NewName: litNew}
	g = planner.BuildGraph([]change.Change{
		ren2,
		&change.SetTBLPropertiesChange{Base: change.Base{Table: newP}, Properties: map[string]string{"k": "v"}},
		&change.AddColumnChange{Base: change.Base{Table: newP}, Column: config.Column{Name: "a", Type: typINT}},
		&change.DropColumnChange{Base: change.Base{Table: newP}, ColumnName: "d"},
	})
	assert.Equal(t, []planner.Node{{Step: 1}, {Step: 2, Deps: []int{0}}, {Step: 3, Deps: []int{1}}, {Step: 0, Deps: []int{0, 1, 2}}, {Step: 4, Deps: []int{2, 3}}}, g.Nodes)

	// Two destructive steps share the one barrier; the second also chains to the first (same table).
	g = planner.BuildGraph([]change.Change{add("a"), drop, &change.DropTableChange{Base: change.Base{Table: p}}})
	assert.Equal(t, []planner.Node{{Step: 1}, {Step: 0, Deps: []int{0}}, {Step: 2, Deps: []int{0, 1}}, {Step: 3, Deps: []int{2, 1}}}, g.Nodes)
}

// The edges stay linear: a plan of 1000 steps of one table and one of 1000 tables with drops.
func TestBuildGraph_LinearEdgesAndDeterministic(t *testing.T) {
	var chain, many []change.Change
	for i := 0; i < 1000; i++ {
		chain = append(chain, &change.AddColumnChange{Base: change.Base{Table: testPath}, Column: config.Column{Name: "c", Type: typINT}})
		tp := change.TablePath{Catalog: litCat, Schema: litSch, Name: "t" + string(rune('a'+i%26)) + string(rune('a'+i/26%26))}
		many = append(many, &change.DropColumnChange{Base: change.Base{Table: tp}, ColumnName: "x"})
	}
	for _, plan := range [][]change.Change{chain, many} {
		g := planner.BuildGraph(plan)
		edges := 0
		for _, n := range g.Nodes {
			edges += len(n.Deps)
		}
		assert.LessOrEqual(t, edges, 2*len(plan)+1, "linear number of edges")
		assert.Equal(t, g, planner.BuildGraph(plan), "deterministic")
	}
}
