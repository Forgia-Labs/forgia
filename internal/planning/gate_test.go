//go:build unix

package planning

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	gFD  = ".forgia/fd/FD-1"
	gSDD = ".forgia/fd/FD-1/sdd/SDD-1"
)

func lifecycleDocText(kind, status string, approved bool) string {
	hist := `{"at":"2026-12-05T10:00:00Z","from":null,"to":"planned"}`
	if approved {
		hist += `,{"at":"2026-12-05T11:00:00Z","from":"planned","to":"` + status + `"}`
	}
	return `{"history":[` + hist + `],"kind":"` + kind + `","schema":"forgia.lifecycle/v1","status":"` + status + `"}` + "\n"
}

func plannedLC() string  { return lifecycleDocText("fd", "planned", false) }
func approvedLC() string { return lifecycleDocText("fd", "approved", true) }
func readyLC() string    { return lifecycleDocText("sdd", "ready", true) }
func sddPlannedLC() string {
	return lifecycleDocText("sdd", "planned", false)
}

// pairFiles returns a pair folder's contract files with the given lifecycle.
func pairFiles(folder, id, lifecycle string) map[string]string {
	return map[string]string{
		folder + "/" + id + ".json": `{"id":"` + id + `","goal":"one"}` + "\n",
		folder + "/" + id + ".md":   "---\nid: " + id + "\nstatus: planned\n---\ntext\n",
		folder + "/lifecycle.json":  lifecycle,
	}
}

func merged(ms ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range ms {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// diffRun snapshots a project before and after mutate and returns the changes
// and warnings of the diff.
func diffRun(t *testing.T, method string, setup map[string]string, mutate func(p *project)) ([]Change, []string) {
	t.Helper()
	p := newProject(t)
	for rel, c := range setup {
		p.write(rel, c)
	}
	before, err := takeSnapshot(p.root, false)
	if err != nil {
		t.Fatal(err)
	}
	mutate(p)
	after, err := takeSnapshot(p.root, false)
	if err != nil {
		t.Fatal(err)
	}
	return diffSnapshots(before, after, method)
}

func (p *project) remove(rel string) {
	p.t.Helper()
	if err := os.Remove(filepath.Join(p.root, filepath.FromSlash(rel))); err != nil {
		p.t.Fatal(err)
	}
}

func gateLines(ws []string) []string {
	var out []string
	for _, w := range ws {
		if strings.HasPrefix(w, "gate change: ") {
			out = append(out, w)
		}
	}
	return out
}

func hasFlag(ws []string) bool {
	for _, w := range ws {
		if w == WarnGateFieldsNonReview {
			return true
		}
	}
	return false
}

func legacyLines(ws []string) []string {
	var out []string
	for _, w := range ws {
		if strings.HasPrefix(w, "gate field changed: ") {
			out = append(out, w)
		}
	}
	return out
}

func TestPairedGate(t *testing.T) {
	fdPlanned := pairFiles(gFD, "FD-1", plannedLC())
	fdApproved := pairFiles(gFD, "FD-1", approvedLC())
	sddReady := merged(pairFiles(gFD, "FD-1", approvedLC()), pairFiles(gSDD, "SDD-1", readyLC()))
	sddPlanned := merged(pairFiles(gFD, "FD-1", approvedLC()), pairFiles(gSDD, "SDD-1", sddPlannedLC()))
	cases := []struct {
		name    string
		method  string
		setup   map[string]string
		mutate  func(p *project)
		want    []string // exact gate change lines
		flagged bool
	}{
		{name: "lifecycle added by a direct write without a contract", method: "fd-new", setup: nil,
			mutate: func(p *project) { p.write(gFD+"/lifecycle.json", plannedLC()) },
			want:   []string{"gate change: " + gFD + "/lifecycle.json: lifecycle added"}, flagged: true},
		{name: "lifecycle added with an approved status", method: "fd-new", setup: nil,
			mutate: func(p *project) { p.write(gFD+"/lifecycle.json", approvedLC()) },
			want:   []string{"gate change: " + gFD + "/lifecycle.json: lifecycle added"}, flagged: true},
		{name: "lifecycle modified", method: "fd-new", setup: fdPlanned,
			mutate: func(p *project) { p.write(gFD+"/lifecycle.json", approvedLC()) },
			want:   []string{"gate change: " + gFD + "/lifecycle.json: lifecycle modified"}, flagged: true},
		{name: "lifecycle deleted", method: "fd-new", setup: fdPlanned,
			mutate: func(p *project) { p.remove(gFD + "/lifecycle.json") },
			want:   []string{"gate change: " + gFD + "/lifecycle.json: lifecycle deleted"}, flagged: true},
		{name: "planned lifecycle created together with a new pair", method: "fd-new", setup: nil,
			mutate: func(p *project) {
				for rel, c := range fdPlanned {
					p.write(rel, c)
				}
			}, want: nil, flagged: false},
		{name: "planned lifecycle added to an existing pair", method: "fd-new",
			setup:  map[string]string{gFD + "/FD-1.json": "{}\n", gFD + "/FD-1.md": "x\n"},
			mutate: func(p *project) { p.write(gFD+"/lifecycle.json", plannedLC()) },
			want:   []string{"gate change: " + gFD + "/lifecycle.json: lifecycle added"}, flagged: true},
		{name: "delete and recreate an approved pair in one run", method: "fd-new", setup: fdApproved,
			mutate: func(p *project) {
				for rel := range fdApproved {
					p.remove(rel)
				}
				for rel, c := range fdPlanned {
					p.write(rel, c)
				}
				p.write(gFD+"/FD-1.json", `{"id":"FD-1","goal":"recreated"}`+"\n")
			},
			want: []string{
				"gate change: " + gFD + "/FD-1.json: contract modified",
				"gate change: " + gFD + "/lifecycle.json: lifecycle modified",
			}, flagged: true},
		{name: "SDD pair created under an already approved FD", method: "fd-sdd", setup: fdApproved,
			mutate: func(p *project) {
				for rel, c := range pairFiles(gSDD, "SDD-1", sddPlannedLC()) {
					p.write(rel, c)
				}
			}, want: nil, flagged: false},
		{name: "WORKLOG status change inside a paired folder", method: "fd-new", setup: merged(sddReady, map[string]string{gSDD + "/WORKLOG.md": "---\nstatus: planned\n---\n"}),
			mutate: func(p *project) { p.write(gSDD+"/WORKLOG.md", "---\nstatus: approved\nreviewed: true\n---\nlog\n") },
			want:   nil, flagged: false},
		{name: "paired Markdown edit of an approved FD", method: "fd-new", setup: fdApproved,
			mutate: func(p *project) {
				p.write(gFD+"/FD-1.md", "---\nid: FD-1\nstatus: approved\nreviewed: true\nreviewer: x\n---\nchanged\n")
			},
			want: []string{"gate change: " + gFD + "/FD-1.md: contract modified"}, flagged: true},
		{name: "contract JSON and Markdown of an approved FD", method: "fd-new", setup: fdApproved,
			mutate: func(p *project) {
				p.write(gFD+"/FD-1.json", "{\"id\":\"FD-1\",\"goal\":\"two\"}\n")
				p.write(gFD+"/FD-1.md", "other\n")
			},
			want: []string{"gate change: " + gFD + "/FD-1.json: contract modified", "gate change: " + gFD + "/FD-1.md: contract modified"}, flagged: true},
		{name: "contract JSON and Markdown of a ready SDD", method: "fd-sdd", setup: sddReady,
			mutate: func(p *project) {
				p.write(gSDD+"/SDD-1.json", "{\"id\":\"SDD-1\",\"goal\":\"two\"}\n")
				p.remove(gSDD + "/SDD-1.md")
			},
			want: []string{"gate change: " + gSDD + "/SDD-1.json: contract modified", "gate change: " + gSDD + "/SDD-1.md: contract deleted"}, flagged: true},
		{name: "contract of a planned FD", method: "fd-new", setup: fdPlanned,
			mutate: func(p *project) {
				p.write(gFD+"/FD-1.json", "{\"id\":\"FD-1\",\"goal\":\"two\"}\n")
				p.write(gFD+"/FD-1.md", "other\n")
			}, want: nil, flagged: false},
		{name: "contract of a planned SDD", method: "fd-sdd", setup: sddPlanned,
			mutate: func(p *project) {
				p.write(gSDD+"/SDD-1.json", "{\"id\":\"SDD-1\",\"goal\":\"two\"}\n")
				p.write(gSDD+"/SDD-1.md", "other\n")
			}, want: nil, flagged: false},
		{name: "record write", method: "fd-sdd", setup: sddPlanned,
			mutate: func(p *project) { p.write(gSDD+"/attempts/001/attempt.json", "{}\n") },
			want:   []string{"gate change: " + gSDD + "/attempts/001/attempt.json: record added"}, flagged: true},
		{name: "finalization write", method: "fd-sdd", setup: sddPlanned,
			mutate: func(p *project) { p.write(gSDD+"/finalization.json", "{}\n") },
			want:   []string{"gate change: " + gSDD + "/finalization.json: record added"}, flagged: true},
		{name: "unparsable lifecycle makes the contract gated", method: "fd-new",
			setup:  merged(fdPlanned, map[string]string{gFD + "/lifecycle.json": "{not json"}),
			mutate: func(p *project) { p.write(gFD+"/FD-1.md", "changed\n") },
			want:   []string{"gate change: " + gFD + "/FD-1.md: contract modified"}, flagged: true},
		{name: "oversize lifecycle counts as unparsable", method: "fd-new",
			setup:  merged(fdPlanned, map[string]string{gFD + "/lifecycle.json": `{"status":"planned","pad":"` + strings.Repeat("x", maxGateFileBytes+10) + `"}`}),
			mutate: func(p *project) { p.write(gFD+"/FD-1.md", "changed\n") },
			want:   []string{"gate change: " + gFD + "/FD-1.md: contract modified"}, flagged: true},
		{name: "oversize lifecycle change", method: "fd-new", setup: fdPlanned,
			mutate: func(p *project) {
				p.write(gFD+"/lifecycle.json", `{"status":"planned","pad":"`+strings.Repeat("x", maxGateFileBytes+10)+`"}`)
			},
			want: []string{"gate change: " + gFD + "/lifecycle.json: lifecycle modified"}, flagged: true},
		{name: "correlation by folder: an approved FD elsewhere does not gate", method: "fd-new",
			setup: merged(fdPlanned, pairFiles(".forgia/fd/FD-2", "FD-2", approvedLC())),
			mutate: func(p *project) {
				p.write(gFD+"/FD-1.md", "changed\n")
			}, want: nil, flagged: false},
		{name: "fd-review is not exempt", method: "fd-review", setup: fdApproved,
			mutate: func(p *project) { p.write(gFD+"/FD-1.md", "changed\n") },
			want:   []string{"gate change: " + gFD + "/FD-1.md: contract modified"}, flagged: true},
		{name: "lifecycle symlink", method: "fd-new", setup: fdPlanned,
			mutate: func(p *project) {
				p.remove(gFD + "/lifecycle.json")
				if err := os.Symlink("/etc/hosts", filepath.Join(p.root, gFD, "lifecycle.json")); err != nil {
					t.Skip("symlinks unavailable")
				}
			},
			want: []string{"gate change: " + gFD + "/lifecycle.json: lifecycle symlink"}, flagged: true},
		{name: "lifecycle missing while the contract existed", method: "fd-new", setup: fdPlanned,
			mutate: func(p *project) {
				p.remove(gFD + "/lifecycle.json")
				p.write(gFD+"/FD-1.md", "changed\n")
			},
			want: []string{"gate change: " + gFD + "/FD-1.md: contract modified", "gate change: " + gFD + "/lifecycle.json: lifecycle deleted"}, flagged: true},
		{name: "files that are never gated", method: "fd-new", setup: fdApproved,
			mutate: func(p *project) {
				p.write(gFD+"/.FD-1.md.pending", "pending\n")
				p.write(gFD+"/FD-9.json", "{}\n")
				p.write(gFD+"/attempts/001/attempt.json", "{}\n")
				p.write(gFD+"/notes.md", "---\nstatus: approved\n---\n")
				p.write(gSDD+"/SDD-1.txt", "x\n")
			}, want: nil, flagged: false},
		{name: "pair created with an approved lifecycle: the lifecycle gates, the contract does not", method: "fd-new", setup: nil,
			mutate: func(p *project) {
				for rel, c := range pairFiles(gFD, "FD-1", approvedLC()) {
					p.write(rel, c)
				}
			},
			want: []string{"gate change: " + gFD + "/lifecycle.json: lifecycle added"}, flagged: true},
		{name: "SDD lifecycle ready added gated, planned SDD lifecycle created with its pair is not", method: "fd-sdd", setup: fdApproved,
			mutate: func(p *project) {
				for rel, c := range pairFiles(gSDD, "SDD-1", readyLC()) {
					p.write(rel, c)
				}
			},
			want: []string{"gate change: " + gSDD + "/lifecycle.json: lifecycle added"}, flagged: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, ws := diffRun(t, tc.method, tc.setup, tc.mutate)
			got := gateLines(ws)
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Fatalf("gate lines\n got %q\nwant %q\nall %q", got, tc.want, ws)
			}
			if hasFlag(ws) != tc.flagged {
				t.Fatalf("flag %v, want %v: %q", hasFlag(ws), tc.flagged, ws)
			}
			if l := legacyLines(ws); len(l) != 0 {
				t.Fatalf("a paired path produced a legacy gate line: %q", l)
			}
		})
	}
}

func TestLegacyGateIsUnchanged(t *testing.T) {
	legacy := map[string]string{
		".forgia/fd/FD-001.md":        "---\nid: FD-001\nstatus: planned\nreviewed: false\n---\nbody\n",
		".forgia/fd/FD-002-slug.md":   "---\nid: FD-002\nstatus: planned\n---\nbody\n",
		".forgia/sdd/FD-001/SDD-1.md": "---\nid: SDD-1\nstatus: planned\n---\nbody\n",
	}
	mutate := func(p *project) {
		p.write(".forgia/fd/FD-001.md", "---\nid: FD-001\nstatus: approved\nreviewed: true\nreviewer: \"Someone\"\n---\nbody\n")
		p.write(".forgia/fd/FD-002-slug.md", "---\nid: FD-002\nstatus: approved\n---\nbody\n")
		p.write(".forgia/sdd/FD-001/SDD-1.md", "---\nid: SDD-1\nstatus: done\n---\nbody\n")
		p.write(".forgia/fd/FD-003.md", "---\nid: FD-003\nstatus: approved\n---\nx\n")
		p.write(".forgia/fd/FD-004.md", "---\nid: FD-004\nstatus: planned\nreviewed: false\n---\nx\n")
	}
	want := []string{
		`gate field changed: .forgia/fd/FD-001.md: reviewed "false" -> "true"`,
		`gate field changed: .forgia/fd/FD-001.md: reviewer "" -> "Someone"`,
		`gate field changed: .forgia/fd/FD-001.md: status "planned" -> "approved"`,
		`gate field changed: .forgia/fd/FD-002-slug.md: status "planned" -> "approved"`,
		`gate field changed: .forgia/fd/FD-003.md: status "" -> "approved"`,
		`gate field changed: .forgia/sdd/FD-001/SDD-1.md: status "planned" -> "done"`,
	}
	for _, method := range []string{"fd-new", "fd-review"} {
		_, ws := diffRun(t, method, legacy, mutate)
		if got := legacyLines(ws); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%s legacy lines\n got %q\nwant %q", method, got, want)
		}
		if len(gateLines(ws)) != 0 {
			t.Fatalf("%s: legacy paths produced paired lines: %q", method, ws)
		}
		if hasFlag(ws) != (method != "fd-review") {
			t.Fatalf("%s: flag %v", method, hasFlag(ws))
		}
	}
}

func TestClassifyPaired(t *testing.T) {
	cases := []struct {
		path   string
		in     bool
		folder string
		role   string
		sdd    bool
	}{
		{".forgia/fd/FD-1/lifecycle.json", true, gFD, "lifecycle", false},
		{".forgia/fd/FD-1/FD-1.json", true, gFD, "contract", false},
		{".forgia/fd/FD-1/FD-1.md", true, gFD, "contract", false},
		{".forgia/fd/FD-1/FD-2.md", true, gFD, "", false},
		{".forgia/fd/FD-1/WORKLOG.md", true, gFD, "", false},
		{".forgia/fd/FD-1/sdd/SDD-1/lifecycle.json", true, gSDD, "lifecycle", true},
		{".forgia/fd/FD-1/sdd/SDD-1/SDD-1.md", true, gSDD, "contract", true},
		{".forgia/fd/FD-1/sdd/SDD-1/finalization.json", true, gSDD, "record", true},
		{".forgia/fd/FD-1/sdd/SDD-1/attempts/001/attempt.json", true, gSDD, "record", true},
		{".forgia/fd/FD-1/sdd/SDD-1/attempts", true, gSDD, "", true},
		{".forgia/fd/FD-1/sdd/SDD-1/.SDD-1.md.pending", true, gSDD, "", true},
		{".forgia/fd/FD-1/sdd/bad/x.json", true, "", "", false},
		{".forgia/fd/FD-1/sdd", true, gFD, "", false},
		{".forgia/fd/FD-1.md", false, "", "", false},
		{".forgia/fd/FD-1-slug.md", false, "", "", false},
		{".forgia/fd/_templates/x.md", false, "", "", false},
		{".forgia/sdd/FD-1/SDD-1.md", false, "", "", false},
		{".forgia/fd/FD-toolongtoolong/x.md", false, "", "", false},
	}
	for _, tc := range cases {
		c, in := classifyPaired(tc.path)
		if in != tc.in || c.folder != tc.folder || c.role != tc.role || c.sdd != tc.sdd {
			t.Errorf("classifyPaired(%q) = %+v %v", tc.path, c, in)
		}
	}
	if wantsGate(".forgia/fd/FD-1/FD-1.md") || !wantsGate(".forgia/fd/FD-1.md") || !wantsGate(".forgia/sdd/FD-1/SDD-1.md") || wantsGate(".forgia/fd/FD-1/lifecycle.json") {
		t.Error("wantsGate must exclude paired folders only")
	}
	if !isLifecyclePath(".forgia/fd/FD-1/sdd/SDD-1/lifecycle.json") || isLifecyclePath(".forgia/sdd/lifecycle.json") {
		t.Error("isLifecyclePath")
	}
}

func TestParseLifecycle(t *testing.T) {
	cases := []struct {
		name   string
		data   []byte
		parsed bool
		status string
		first  bool
	}{
		{"planned first entry", []byte(plannedLC()), true, "planned", true},
		{"approved", []byte(approvedLC()), true, "approved", false},
		{"planned with two entries", []byte(`{"status":"planned","history":[{"from":null,"to":"planned"},{"from":"planned","to":"planned"}]}`), true, "planned", false},
		{"no status", []byte(`{"history":[]}`), false, "", false},
		{"invalid json", []byte(`{`), false, "", false},
		{"trailing data", []byte(`{"status":"planned"} {}`), false, "", false},
		{"too large (nil)", nil, false, "", false},
	}
	for _, tc := range cases {
		parsed, status, first := parseLifecycle(tc.data)
		if parsed != tc.parsed || status != tc.status || first != tc.first {
			t.Errorf("%s: %v %q %v", tc.name, parsed, status, first)
		}
	}
}

// --- through Run with the fake claude harness ---

func TestGateThroughRunWithTheFakeHarness(t *testing.T) {
	t.Run("direct lifecycle write is reported", func(t *testing.T) {
		p := newProject(t)
		body := `cd '` + p.root + `'
mkdir -p ` + gFD + `
printf '%s' '` + strings.TrimSpace(approvedLC()) + `' > ` + gFD + `/lifecycle.json
echo '` + okJSON + `'`
		f := newFake(t, "claude", body)
		res, err := Run(context.Background(), p.request(f, claudeProfile(f)))
		if err != nil {
			t.Fatal(err)
		}
		if got := gateLines(res.Warnings); len(got) != 1 || !strings.Contains(got[0], "lifecycle added") || !hasFlag(res.Warnings) {
			t.Fatalf("warnings %q", res.Warnings)
		}
	})
	t.Run("a new pair shows no gate lines", func(t *testing.T) {
		p := newProject(t)
		body := `cd '` + p.root + `'
mkdir -p ` + gFD + `
printf '%s' '` + strings.TrimSpace(plannedLC()) + `' > ` + gFD + `/lifecycle.json
printf '{"id":"FD-1"}' > ` + gFD + `/FD-1.json
printf 'x' > ` + gFD + `/FD-1.md
echo '` + okJSON + `'`
		f := newFake(t, "claude", body)
		res, err := Run(context.Background(), p.request(f, claudeProfile(f)))
		if err != nil {
			t.Fatal(err)
		}
		if len(gateLines(res.Warnings)) != 0 || hasFlag(res.Warnings) {
			t.Fatalf("warnings %q", res.Warnings)
		}
		if len(res.VaultChanges) != 3 {
			t.Fatalf("the vault changes of a pair stay reported: %+v", res.VaultChanges)
		}
	})
	t.Run("an approved FD edited through the pair is flagged for fd-review too", func(t *testing.T) {
		p := newProject(t)
		for rel, c := range pairFiles(gFD, "FD-1", approvedLC()) {
			p.write(rel, c)
		}
		body := `cd '` + p.root + `'
printf 'changed' > ` + gFD + `/FD-1.md
echo '` + okJSON + `'`
		f := newFake(t, "claude", body)
		req := p.request(f, claudeProfile(f))
		req.Method = "fd-review"
		res, err := Run(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if got := gateLines(res.Warnings); len(got) != 1 || !hasFlag(res.Warnings) {
			t.Fatalf("warnings %q", res.Warnings)
		}
	})
}

func TestSnapshotLimitsStayTheSameWithPairedFiles(t *testing.T) {
	old := maxSnapshotFiles
	maxSnapshotFiles = 3
	t.Cleanup(func() { maxSnapshotFiles = old })
	p := newProject(t) // two files
	for rel, c := range pairFiles(gFD, "FD-1", plannedLC()) {
		p.write(rel, c)
	}
	snap, err := takeSnapshot(p.root, false)
	if err != nil || !snap.skipped || len(snap.entries) != 0 {
		t.Fatalf("snapshot over the file limit must be skipped: %+v %v", snap, err)
	}
}
