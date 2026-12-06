package contract

import (
	"fmt"
	"strings"
	"testing"
)

func TestCheckDependencies(t *testing.T) {
	msgs := func(is []Issue) string {
		var out []string
		for _, i := range is {
			out = append(out, i.Rule+"/"+i.Severity+": "+i.Message)
		}
		return strings.Join(out, " | ")
	}
	cases := []struct {
		name  string
		edges map[string][]string
		want  string
	}{
		{"acyclic", map[string][]string{"SDD-001": nil, "SDD-002": {"SDD-001"}, "SDD-003": {"SDD-001", "SDD-002"}}, ""},
		{"two-node cycle", map[string][]string{"SDD-001": {"SDD-002"}, "SDD-002": {"SDD-001"}},
			"dependency_cycle/error: cycle among SDD-001, SDD-002"},
		{"three-node cycle", map[string][]string{"SDD-003": {"SDD-001"}, "SDD-001": {"SDD-002"}, "SDD-002": {"SDD-003"}},
			"dependency_cycle/error: cycle among SDD-001, SDD-002, SDD-003"},
		{"two disjoint cycles, sorted", map[string][]string{"SDD-004": {"SDD-003"}, "SDD-003": {"SDD-004"}, "SDD-001": {"SDD-002"}, "SDD-002": {"SDD-001"}},
			"dependency_cycle/error: cycle among SDD-001, SDD-002 | dependency_cycle/error: cycle among SDD-003, SDD-004"},
		{"self edge is upstream's business", map[string][]string{"SDD-001": {"SDD-001"}}, ""},
		{"unknown target is a warning", map[string][]string{"SDD-001": {"SDD-009"}},
			"dependency_unknown/warning: SDD-001 depends on SDD-009, which is neither planned by the FD nor present on disk"},
		{"cycle with a tail and a duplicate edge", map[string][]string{"SDD-001": {"SDD-002", "SDD-002"}, "SDD-002": {"SDD-001", "SDD-003"}, "SDD-003": nil},
			"dependency_cycle/error: cycle among SDD-001, SDD-002"},
		{"two cycles sharing a node form one component", map[string][]string{"SDD-001": {"SDD-002"}, "SDD-002": {"SDD-001", "SDD-003"}, "SDD-003": {"SDD-002"}},
			"dependency_cycle/error: cycle among SDD-001, SDD-002, SDD-003"},
		{"empty", map[string][]string{}, ""},
	}
	for _, c := range cases {
		if got := msgs(CheckDependencies(c.edges)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
	// determinism over many identical runs (map iteration order)
	edges := map[string][]string{}
	for i := 1; i <= 30; i++ {
		edges[fmt.Sprintf("SDD-%03d", i)] = []string{fmt.Sprintf("SDD-%03d", i%30+1)}
	}
	first := msgs(CheckDependencies(edges))
	for i := 0; i < 20; i++ {
		if msgs(CheckDependencies(edges)) != first {
			t.Fatal("not deterministic")
		}
	}
	if !strings.HasPrefix(first, "dependency_cycle/error: cycle among SDD-001, SDD-002, SDD-003") {
		t.Errorf("big cycle: %.80s", first)
	}
}
