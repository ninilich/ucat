package planner

import "github.com/ninilich/ucat/internal/change"

// Node is one node of the step graph. Step is the 1-based position of the change in Graph.Steps (the i of
// "[i/N]"); 0 marks a barrier: a node that runs no change. Deps are indexes into Graph.Nodes of the nodes
// that must be done before this one starts, in no particular order. Invariant: every dep is smaller than the
// index of the node itself.
type Node struct {
	Step int
	Deps []int
}

// Graph is a plan with its dependencies. Steps is the plan in execution order (the input of BuildGraph,
// not copied). Nodes lists the steps in plan order with the barrier (if any) inserted; the array is a
// topological order, because a dependency always points to a lower index, so there are no cycles.
type Graph struct {
	Steps []change.Change
	Nodes []Node
}

// BuildGraph returns the dependencies of the steps of plan (the result of Plan; it is neither sorted nor
// changed here). Two kinds of edges:
//   - a chain per table: a step depends on the previous step with the same GroupKey;
//   - a barrier: when the plan has a destructive step, one barrier node is put before the first such step.
//     It depends on every step before it, and every destructive step depends on it, so no destructive step
//     starts before every step that stands before the first destructive one is done. The barrier is not a
//     step: it is not counted in Steps and not numbered.
//
// The guarantee rests on the order of the plan, not on the graph: Plan puts the drops last, so the steps
// before the first destructive step are all the non-destructive ones. A plan with a non-destructive step
// after a destructive one would let that step run next to the drops. The same GroupKey chain edges
// serialize the steps of one table (see change.Change.GroupKey).
//
// A plan without destructive steps has no barrier. The number of edges is linear in the number of steps.
func BuildGraph(plan []change.Change) Graph {
	g := Graph{Steps: plan}
	if len(plan) == 0 {
		return g
	}
	g.Nodes = make([]Node, 0, len(plan)+1)
	last := make(map[string]int, len(plan)) // GroupKey -> index of the latest node of that table
	barrier := -1
	for i, ch := range plan {
		if ch.IsDestructive() && barrier < 0 {
			barrier = len(g.Nodes)
			g.Nodes = append(g.Nodes, Node{Deps: allBefore(barrier)})
		}
		var deps []int
		if prev, ok := last[ch.GroupKey()]; ok {
			deps = append(deps, prev)
		}
		if ch.IsDestructive() {
			deps = append(deps, barrier) // the order of deps does not matter
		}
		last[ch.GroupKey()] = len(g.Nodes)
		g.Nodes = append(g.Nodes, Node{Step: i + 1, Deps: deps})
	}
	return g
}

// allBefore returns the indexes 0..n-1, or nil for n == 0.
func allBefore(n int) []int {
	if n == 0 {
		return nil
	}
	deps := make([]int, n)
	for i := range deps {
		deps[i] = i
	}
	return deps
}
