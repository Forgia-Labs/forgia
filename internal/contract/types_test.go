package contract

import (
	"encoding/json"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func TestPaths(t *testing.T) {
	p := FDFiles("FD-12")
	want := PairPaths{
		Dir: ".forgia/fd/FD-12", Markdown: ".forgia/fd/FD-12/FD-12.md", JSON: ".forgia/fd/FD-12/FD-12.json",
		Lifecycle: ".forgia/fd/FD-12/lifecycle.json", Pending: ".forgia/fd/FD-12/.FD-12.md.pending",
	}
	if p != want {
		t.Errorf("FDFiles = %+v", p)
	}
	s := SDDFiles("FD-12", "SDD-001")
	wantS := PairPaths{
		Dir: ".forgia/fd/FD-12/sdd/SDD-001", Markdown: ".forgia/fd/FD-12/sdd/SDD-001/SDD-001.md",
		JSON: ".forgia/fd/FD-12/sdd/SDD-001/SDD-001.json", Lifecycle: ".forgia/fd/FD-12/sdd/SDD-001/lifecycle.json",
		Pending: ".forgia/fd/FD-12/sdd/SDD-001/.SDD-001.md.pending",
	}
	if s != wantS {
		t.Errorf("SDDFiles = %+v", s)
	}
}

func TestRef(t *testing.T) {
	fd := Ref{Kind: vault.DocFD, FD: "FD-1"}
	sdd := Ref{Kind: vault.DocSDD, FD: "FD-1", SDD: "SDD-002"}
	if fd.ID() != "FD-1" || sdd.ID() != "SDD-002" || fd.Schema() != SchemaFD || sdd.Schema() != SchemaSDD {
		t.Fatal("ID/Schema")
	}
	if fd.Paths() != FDFiles("FD-1") || sdd.Paths() != SDDFiles("FD-1", "SDD-002") {
		t.Fatal("Paths")
	}
	if fd.String() != "FD-1" || sdd.String() != "FD-1/SDD-002" {
		t.Fatal("String")
	}
	for _, r := range []Ref{fd, sdd} {
		if err := r.Validate(); err != nil {
			t.Errorf("%v: %v", r, err)
		}
	}
	bad := []Ref{
		{Kind: vault.DocFD, FD: "FD-"},
		{Kind: vault.DocFD, FD: "FD-1", SDD: "SDD-1"},
		{Kind: vault.DocSDD, FD: "x", SDD: "SDD-1"},
		{Kind: vault.DocSDD, FD: "FD-1", SDD: "SDD-"},
		{Kind: "adr", FD: "FD-1"},
	}
	for _, r := range bad {
		if vault.CodeOf(r.Validate()) != vault.CodeInvalidInput {
			t.Errorf("%+v accepted", r)
		}
	}
}

// TestTypesMirrorSchemas decodes every valid fixture into its Go type and
// checks that re-marshaling is semantically identical (no member is lost).
func TestTypesMirrorSchemas(t *testing.T) {
	cases := []struct {
		name string
		doc  func() obj
		into func() any
	}{
		{"fd", fdDoc, func() any { return new(FD) }},
		{"sdd", sddDoc, func() any { return new(SDD) }},
		{"lifecycle approved", lifecycleApprovedDoc, func() any { return new(Lifecycle) }},
		{"lifecycle sdd", lifecycleSDDReadyDoc, func() any { return new(Lifecycle) }},
		{"lifecycle rejected", lifecycleRejectedDoc, func() any { return new(Lifecycle) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := mustJSON(t, tc.doc())
			out := tc.into()
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatal(err)
			}
			back, err := json.Marshal(out)
			if err != nil {
				t.Fatal(err)
			}
			a, _ := Canonical(raw)
			b, _ := Canonical(back)
			if string(a) != string(b) {
				t.Errorf("type loses data\n in: %s\nout: %s", a, b)
			}
		})
	}
}
