package archive

import (
	"testing"
)

func fx(p string, c byte, n int64) File { return File{LogicalPath: p, SHA256: hex64(c), Size: n} }

func TestManifestRevisions(t *testing.T) {
	files := []File{fx("fd/FD-1/sdd/SDD-1/b.json", 'b', 2), fx("fd/FD-1/sdd/SDD-1/a.md", 'a', 1)}
	sdd := Manifest{Kind: KindSDD, ID: "SDD-1", FD: "FD-1", Files: files}
	fdm := Manifest{Kind: KindFD, ID: "FD-1", Files: []File{fx("fd/FD-1/FD-1.md", 'c', 3)}}
	leg := Manifest{Kind: KindLegacyFD, ID: "FD-7", Files: []File{fx("fd/FD-7.md", 'd', 4), fx("sdd/FD-7/SDD-1.md", 'e', 5)}}
	golden := map[string]string{}
	for name, m := range map[string]Manifest{"sdd": sdd, "fd": fdm, "legacy": leg} {
		rev, err := m.Revision()
		if err != nil || !validRev(rev) {
			t.Fatalf("%s: %q %v", name, rev, err)
		}
		golden[name] = rev
	}
	canon, err := sdd.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	// keys are JCS sorted: fd, files, id, kind
	wantCanon := `{"fd":"FD-1","files":[{"logical_path":"fd/FD-1/sdd/SDD-1/a.md","sha256":"` + hex64('a') + `","size":1},{"logical_path":"fd/FD-1/sdd/SDD-1/b.json","sha256":"` + hex64('b') + `","size":2}],"id":"SDD-1","kind":"sdd"}`
	if string(canon) != wantCanon {
		t.Errorf("canonical:\n%s\nwant\n%s", canon, wantCanon)
	}
	// order independence
	rev := Manifest{Kind: KindSDD, ID: "SDD-1", FD: "FD-1", Files: []File{files[1], files[0]}}
	if r, _ := rev.Revision(); r != golden["sdd"] {
		t.Error("revision depends on the input order")
	}
	// every change moves the revision
	variants := map[string]Manifest{
		"byte":  {Kind: KindSDD, ID: "SDD-1", FD: "FD-1", Files: []File{fx("fd/FD-1/sdd/SDD-1/b.json", 'f', 2), files[1]}},
		"size":  {Kind: KindSDD, ID: "SDD-1", FD: "FD-1", Files: []File{fx("fd/FD-1/sdd/SDD-1/b.json", 'b', 3), files[1]}},
		"path":  {Kind: KindSDD, ID: "SDD-1", FD: "FD-1", Files: []File{fx("fd/FD-1/sdd/SDD-1/c.json", 'b', 2), files[1]}},
		"id":    {Kind: KindSDD, ID: "SDD-2", FD: "FD-1", Files: files},
		"fd":    {Kind: KindSDD, ID: "SDD-1", FD: "FD-2", Files: files},
		"extra": {Kind: KindSDD, ID: "SDD-1", FD: "FD-1", Files: append(append([]File{}, files...), fx("x", 'a', 0))},
	}
	for name, m := range variants {
		if r, err := m.Revision(); err != nil || r == golden["sdd"] {
			t.Errorf("%s: unchanged revision (%v)", name, err)
		}
	}
	if golden["fd"] == golden["legacy"] || golden["fd"] == golden["sdd"] {
		t.Error("kinds share a revision")
	}
	kindChange := Manifest{Kind: KindLegacyFD, ID: "FD-1", Files: fdm.Files}
	if r, _ := kindChange.Revision(); r == golden["fd"] {
		t.Error("kind does not change the revision")
	}
	for _, bad := range []Manifest{{Kind: "x", ID: "FD-1"}, {Kind: KindSDD, ID: "SDD-1"}, {Kind: KindFD, ID: "SDD-1"}, {Kind: KindFD, ID: "FD-1", FD: "FD-1"}} {
		if _, err := bad.Canonical(); err == nil {
			t.Errorf("%+v accepted", bad)
		}
		if _, err := bad.Revision(); err == nil {
			t.Errorf("%+v revision accepted", bad)
		}
	}
}

// The golden revisions pin the manifest format.
func TestManifestGoldenRevisions(t *testing.T) {
	m := Manifest{Kind: KindSDD, ID: "SDD-001", FD: "FD-3fa2", Files: []File{
		{"fd/FD-3fa2/sdd/SDD-001/SDD-001.json", hex64('1'), 100},
		{"fd/FD-3fa2/sdd/SDD-001/SDD-001.md", hex64('2'), 200},
		{"fd/FD-3fa2/sdd/SDD-001/lifecycle.json", hex64('3'), 300}}}
	got, err := m.Revision()
	if err != nil {
		t.Fatal(err)
	}
	const want = "a60255456c6360c24d41b551a73b5d25f6964ce10b6d9f63973868a956023df3"
	if got != want {
		t.Errorf("sdd golden: got %s", got)
	}
	f := Manifest{Kind: KindFD, ID: "FD-3fa2", Files: []File{{"fd/FD-3fa2/FD-3fa2.json", hex64('4'), 10}}}
	if got, _ := f.Revision(); got != "b21524bbad946fda1bdbceaebc1f2e1f59ad4b8b0b39665dba7947ad59f00349" {
		t.Errorf("fd golden: got %s", got)
	}
	l := Manifest{Kind: KindLegacyFD, ID: "FD-0007", Files: []File{{"fd/FD-0007.md", hex64('5'), 10}, {"sdd/FD-0007/SDD-001.md", hex64('6'), 20}}}
	if got, _ := l.Revision(); got != "de564118a6c6e99188d37917bf34ae93d690764a360521d4e93fa9dbf0ef3f50" {
		t.Errorf("legacy golden: got %s", got)
	}
}

func TestMembersDigest(t *testing.T) {
	a := MemberRef{Member: hex64('a') + "/x", LogicalPath: "x", SHA256: hex64('1'), Size: 1}
	b := MemberRef{Member: hex64('a') + "/y", LogicalPath: "y", SHA256: hex64('2'), Size: 2}
	d1, err := MembersDigest([]MemberRef{a, b})
	if err != nil {
		t.Fatal(err)
	}
	d2, _ := MembersDigest([]MemberRef{b, a})
	if d1 != d2 {
		t.Error("order dependent")
	}
	b.Size = 3
	if d3, _ := MembersDigest([]MemberRef{a, b}); d3 == d1 {
		t.Error("size ignored")
	}
	if d1 != "665c5d9845ff9442fe2a5e94ab64bc8dcce89a93419a453f559b5a12ab90403a" {
		t.Errorf("members digest golden: %s", d1)
	}
	e, err := MembersDigest(nil)
	if err != nil || !validRev(e) {
		t.Errorf("empty: %q %v", e, err)
	}
}

func TestFilesFromMembers(t *testing.T) {
	r1, r2 := hex64('a'), hex64('b')
	ms := []MemberRef{
		{Member: r1 + "/z", SHA256: hex64('1'), Size: 1}, {Member: r2 + "/q", SHA256: hex64('2'), Size: 2},
		{Member: r1 + "/a", SHA256: hex64('3'), Size: 3},
	}
	got, err := FilesFromMembers(ms, r1)
	if err != nil || len(got) != 2 || got[0].LogicalPath != "a" || got[1].LogicalPath != "z" {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := FilesFromMembers(ms, hex64('c')); err == nil {
		t.Error("empty result accepted")
	}
}
