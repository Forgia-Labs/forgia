package archive

import (
	"bytes"
	"strings"
	"testing"
)

func sampleJournal(kind string) Journal {
	j := Journal{Txn: txn1, Kind: kind, State: "planned", CreatedAt: tm, UpdatedAt: tm,
		Transitions: []JournalTransition{{"planned", tm}}}
	if kind == "pack" {
		j.Prune = true
		j.Items = []JournalItem{{Identity: "sdd:FD-3fa2/SDD-001", ItemRevision: hex64('a'), Sequence: 1, Terminal: "finalized",
			ContractRevision: hex64('c'), ArchivedAt: tm, Action: "new", Pack: pk1}}
		j.Packs = []JournalPack{{Name: pk1, Items: []string{hex64('a')}, Members: 3, MembersDigest: hex64('d')}}
	} else {
		j.Sources = []JournalSource{{Pack: pk1, PackSHA256: hex64('a'), Size: 10, IndexSHA256: hex64('b')}}
	}
	return j
}

func TestJournalRoundTrip(t *testing.T) {
	sc := testSchemas(t)
	for _, kind := range []string{"pack", "repack"} {
		j := sampleJournal(kind)
		b, err := MarshalJournal(j)
		if err != nil {
			t.Fatal(err)
		}
		if is := sc.Validate(SchemaJournal, b); len(is) != 0 {
			t.Fatalf("%s: marshalled journal fails its schema: %+v", kind, is)
		}
		got, err := ParseJournal(sc, txn1, b)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		b2, _ := MarshalJournal(*got)
		if !bytes.Equal(b, b2) {
			t.Errorf("%s: round trip changes the bytes", kind)
		}
	}
	if JournalRel(txn1) != ".forgia/archive/journal/"+txn1+".json" {
		t.Error("JournalRel")
	}
}

func TestJournalGoRules(t *testing.T) {
	type c struct {
		name string
		mut  func(*Journal)
		kind string
		rule string
	}
	cases := []c{
		{"pack with sources", func(j *Journal) { j.Sources = []JournalSource{{pk1, hex64('a'), 1, hex64('b')}} }, "pack", "journal_kind"},
		{"repack with items", func(j *Journal) { j.Items = sampleJournal("pack").Items }, "repack", "journal_kind"},
		{"repack with prune", func(j *Journal) { j.Prune = true }, "repack", "journal_kind"},
		{"repack without sources", func(j *Journal) { j.Sources = nil }, "repack", "journal_kind"},
		{"bad kind", func(j *Journal) { j.Kind = "x" }, "pack", "journal_kind"},
		{"state not at end", func(j *Journal) { j.State = "built" }, "pack", "journal_state_end"},
		{"no transitions", func(j *Journal) { j.Transitions = nil }, "pack", "journal_state_end"},
		{"13 transitions", func(j *Journal) {
			j.Transitions = nil
			for i := 0; i < 13; i++ {
				j.Transitions = append(j.Transitions, JournalTransition{"planned", tm})
			}
		}, "pack", "journal_state_end"},
		{"bad transition", func(j *Journal) { j.Transitions[0].At = "x" }, "pack", "journal_state_end"},
		{"bad state", func(j *Journal) { j.State = "x"; j.Transitions[0].State = "x" }, "pack", "journal_state"},
		{"bad txn", func(j *Journal) { j.Txn = "x" }, "pack", "journal_txn"},
		{"bad time", func(j *Journal) { j.UpdatedAt = "x" }, "pack", "journal_time"},
		{"bad item identity", func(j *Journal) { j.Items[0].Identity = "x" }, "pack", "journal_item"},
		{"item identity with revision", func(j *Journal) { j.Items[0].Identity += "@" + hex64('a') }, "pack", "journal_item"},
		{"bad item action", func(j *Journal) { j.Items[0].Action = "x" }, "pack", "journal_item"},
		{"bad item terminal", func(j *Journal) { j.Items[0].Terminal = "x" }, "pack", "journal_item"},
		{"bad item sequence", func(j *Journal) { j.Items[0].Sequence = 0 }, "pack", "journal_item"},
		{"bad item pack", func(j *Journal) { j.Items[0].Pack = "x" }, "pack", "journal_item"},
		{"bad pack name", func(j *Journal) { j.Packs[0].Name = "x" }, "pack", "journal_pack"},
		{"pack without items", func(j *Journal) { j.Packs[0].Items = nil }, "pack", "journal_pack"},
		{"pack members 0", func(j *Journal) { j.Packs[0].Members = 0 }, "pack", "journal_pack"},
		{"pack bad item revision", func(j *Journal) { j.Packs[0].Items = []string{"x"} }, "pack", "journal_pack"},
		{"bad source", func(j *Journal) { j.Sources[0].Size = 0 }, "repack", "journal_source"},
		{"501 notes", func(j *Journal) { j.Notes = make([]string, 501) }, "pack", "journal_notes"},
		{"long note", func(j *Journal) { j.Notes = []string{strings.Repeat("n", 513)} }, "pack", "journal_notes"},
		{"abort reason on a live journal", func(j *Journal) { j.AbortReason = "x" }, "pack", "journal_abort_reason"},
		{"too many items", func(j *Journal) { j.Items = make([]JournalItem, 2001) }, "pack", "journal_size"},
	}
	for _, c := range cases {
		j := sampleJournal(c.kind)
		c.mut(&j)
		_, err := MarshalJournal(j)
		if err == nil {
			t.Errorf("%s: marshalled", c.name)
			continue
		}
		ruleIs(t, err, c.rule)
	}
	// an aborted journal with a reason is valid
	j := sampleJournal("pack")
	j.State, j.AbortReason = "aborted", "operator request"
	j.Transitions = append(j.Transitions, JournalTransition{"aborted", tm})
	if _, err := MarshalJournal(j); err != nil {
		t.Error(err)
	}
}

func TestParseJournalRules(t *testing.T) {
	sc := testSchemas(t)
	p := validJournalDoc("pack")
	if _, err := ParseJournal(sc, txn1, mj(t, p)); err != nil {
		t.Fatal(err)
	}
	_, err := ParseJournal(sc, "tx-20261205T101500Z-aaaaaaaa", mj(t, p))
	ruleIs(t, err, "journal_txn")
	_, err = ParseJournal(sc, txn1, mj(t, mut(p, del("state"))))
	ruleIs(t, err, "schema")
	bad := mut(p, func(o obj) { o["state"] = "built" }) // transitions end with planned
	_, err = ParseJournal(sc, txn1, mj(t, bad))
	ruleIs(t, err, "journal_state_end")
	bad = mut(p, set("sources", list(obj{"pack": pk1, "pack_sha256": hex64('a'), "size": 1, "index_sha256": hex64('b')})))
	_, err = ParseJournal(sc, txn1, mj(t, bad))
	ruleIs(t, err, "journal_kind")
	_, err = ParseJournal(sc, txn1, []byte("{"))
	ruleIs(t, err, "json_invalid")
}

func TestListJournals(t *testing.T) {
	s, root := testStore(t)
	k := testKit(t)
	if got, err := ListJournals(ctx(), s, k); err != nil || got != nil {
		t.Fatalf("no archive: %v %v", got, err)
	}
	b, _ := MarshalJournal(sampleJournal("pack"))
	writeFile(t, root, JournalRel(txn1), b)
	writeFile(t, root, JournalRel("tx-20261205T101500Z-aaaaaaaa"), []byte("{bad"))
	writeFile(t, root, journalDir+"/notes.txt", []byte("ignored"))
	writeFile(t, root, journalDir+"/tx-20261206T101500Z-bbbbbbbb.json", bytes.Repeat([]byte("a"), maxStoredDoc+1))
	got, err := ListJournals(ctx(), s, k)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("%d journals", len(got))
	}
	byTxn := map[string]JournalFile{}
	for _, jf := range got {
		byTxn[jf.Txn] = jf
	}
	if jf := byTxn[txn1]; jf.Journal == nil || jf.Revision == "" || len(jf.Issues) != 0 {
		t.Errorf("good journal: %+v", jf)
	}
	if jf := byTxn["tx-20261205T101500Z-aaaaaaaa"]; jf.Journal != nil || !hasRule(jf.Issues, "json_invalid") {
		t.Errorf("corrupt journal: %+v", jf)
	}
	if jf := byTxn["tx-20261206T101500Z-bbbbbbbb"]; jf.Journal != nil || !hasRule(jf.Issues, "document_too_large") {
		t.Errorf("oversize journal: %+v", jf)
	}
	if got[0].Txn > got[1].Txn || got[1].Txn > got[2].Txn {
		t.Error("not sorted")
	}
}

func TestJournalWorstCaseSize(t *testing.T) {
	j := sampleJournal("pack")
	j.Items = nil
	j.Packs = nil
	for i := 0; i < 2000; i++ {
		j.Items = append(j.Items, JournalItem{Identity: "sdd:FD-3fa2/SDD-001", ItemRevision: hex64('a'), Sequence: 1<<31 - 1, Terminal: "finalized",
			ContractRevision: hex64('c'), ArchivedAt: tm, Action: "catalogued", Pack: ""})
	}
	j.Packs = []JournalPack{{Name: pk1, Items: []string{hex64('a')}, Members: 2000, MembersDigest: hex64('d')}}
	b, err := MarshalJournal(j)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) >= maxStoredDoc {
		t.Errorf("%d bytes", len(b))
	}
}
