package contract

import (
	"fmt"
	"sort"
	"strings"
)

type depEdge struct{ From, To string }

// dependencyAnalysis finds the strongly connected components of size > 1
// (Tarjan over sorted ids; each member list sorted, the list sorted by its
// first member) and the edges whose target is not a key of edges. Self edges
// are ignored (refused upstream as dependency_self).
func dependencyAnalysis(edges map[string][]string) (cycles [][]string, unknown []depEdge) {
	ids := make([]string, 0, len(edges))
	for id := range edges {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	succ := map[string][]string{}
	for _, id := range ids {
		seen := map[string]bool{}
		for _, t := range edges[id] {
			if seen[t] {
				continue
			}
			seen[t] = true
			if _, ok := edges[t]; !ok {
				unknown = append(unknown, depEdge{id, t})
				continue
			}
			if t != id {
				succ[id] = append(succ[id], t)
			}
		}
		sort.Strings(succ[id])
	}
	sort.Slice(unknown, func(i, j int) bool {
		if unknown[i].From != unknown[j].From {
			return unknown[i].From < unknown[j].From
		}
		return unknown[i].To < unknown[j].To
	})

	index := map[string]int{}
	low := map[string]int{}
	onStack := map[string]bool{}
	var stack []string
	next := 0
	var visit func(v string)
	visit = func(v string) {
		index[v], low[v] = next, next
		next++
		stack = append(stack, v)
		onStack[v] = true
		for _, w := range succ[v] {
			if _, seen := index[w]; !seen {
				visit(w)
				if low[w] < low[v] {
					low[v] = low[w]
				}
			} else if onStack[w] && index[w] < low[v] {
				low[v] = index[w]
			}
		}
		if low[v] == index[v] {
			var comp []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp = append(comp, w)
				if w == v {
					break
				}
			}
			if len(comp) > 1 {
				sort.Strings(comp)
				cycles = append(cycles, comp)
			}
		}
	}
	for _, id := range ids {
		if _, seen := index[id]; !seen {
			visit(id)
		}
	}
	sort.Slice(cycles, func(i, j int) bool { return cycles[i][0] < cycles[j][0] })
	return cycles, unknown
}

func cycleIssue(members []string, path string) Issue {
	return Issue{Rule: "dependency_cycle", Severity: SeverityError, Path: path, Pointer: "/dependencies",
		Message: "cycle among " + strings.Join(members, ", "),
		Repair:  "remove a dependency so that the SDDs of the feature form an acyclic graph"}
}

func unknownIssue(e depEdge, path, ptr string) Issue {
	return Issue{Rule: "dependency_unknown", Severity: SeverityWarning, Path: path, Pointer: ptr,
		Message: fmt.Sprintf("%s depends on %s, which is neither planned by the FD nor present on disk", e.From, e.To),
		Repair:  "add the SDD to planned_sdds of the FD or correct the dependency"}
}

// CheckDependencies analyses the dependency graph of the SDDs of one feature.
// edges maps every known SDD id to the ids it depends on. Each strongly
// connected component of more than one SDD is a dependency_cycle error ("cycle
// among SDD-001, SDD-002", members sorted); a target that is not a key of edges
// is a dependency_unknown warning. Self edges were already refused
// (dependency_self) and are ignored here. The result is sorted and
// deterministic.
func CheckDependencies(edges map[string][]string) []Issue {
	cycles, unknown := dependencyAnalysis(edges)
	var out []Issue
	for _, c := range cycles {
		out = append(out, cycleIssue(c, ""))
	}
	for _, e := range unknown {
		out = append(out, unknownIssue(e, "", ""))
	}
	return out
}
