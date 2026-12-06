package cmd

import (
	"strings"
	"testing"
)

func TestArchiveReleaseInputLimits(t *testing.T) {
	p := newArchProject(t)
	revs, _ := p.packJSON("sdd:"+aFD+"/"+aSDD1, "legacy-fd:"+aLeg1)
	pin := "sdd:" + aFD + "/" + aSDD1 + "@" + revs["sdd:"+aFD+"/"+aSDD1]
	many := make([]string, 2001)
	for i := range many {
		many[i] = `"` + pin + `"`
	}
	for name, c := range map[string]struct {
		stdin string
		args  []string
		exit  int
	}{
		"items file is not an array":  {`{"a":1}`, []string{"--summary", "S", "--items-file", "-"}, 2},
		"items file is not JSON":      {`[`, []string{"--summary", "S", "--items-file", "-"}, 2},
		"items file has a non-string": {`[1]`, []string{"--summary", "S", "--items-file", "-"}, 2},
		"items file missing":          {"", []string{"--summary", "S", "--items-file", "nope.json"}, 2},
		"items file over the limit":   {strings.Repeat(" ", 256<<10+1), []string{"--summary", "S", "--items-file", "-"}, 2},
		"more than 2000 items":        {"[" + strings.Join(many, ",") + "]", []string{"--summary", "S", "--items-file", "-"}, 2},
		"summary file missing":        {"", []string{"--summary-file", "nope.txt", pin}, 2},
		"items twice":                 {`["` + pin + `"]`, []string{"--summary", "S", "--items-file", "-", pin}, 2},
		"bad identity as item":        {"", []string{"--summary", "S", "zzz"}, 2},
		"summary with a secret":       {"", []string{"--summary", "key AKIAIOSFODNN7EXAMPLE", pin}, 4},
		"valid":                       {"", []string{"--summary", "S", pin}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			args := append([]string{"archive", "release", "create", "lim-" + strings.ReplaceAll(name, " ", "-")}, c.args...)
			before := p.tree()
			res := p.run(c.stdin, args...)
			if res.exit != c.exit {
				t.Fatalf("exit %d, want %d: %s %s", res.exit, c.exit, res.stdout, res.stderr)
			}
			if c.exit != 0 && p.tree() != before {
				t.Fatal("a refused release changed the tree")
			}
		})
	}
}
