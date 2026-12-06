package archive

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func seqRef(it CatalogItem) string { return it.Identity + "@" + it.ItemRevision }

func readAll(t *testing.T, rs *Resolver, l *Located) {
	t.Helper()
	for _, f := range l.Files {
		b, err := rs.ReadFile(ctx(), l, f.LogicalPath)
		if err != nil {
			t.Fatalf("%s: %v", f.LogicalPath, err)
		}
		if sha(b) != f.SHA256 || int64(len(b)) != f.Size {
			t.Fatalf("%s: digest differs", f.LogicalPath)
		}
	}
}

func TestResolveByIdentityRevisionAndRead(t *testing.T) {
	w, res := archivedWorld(t, Limits{MaxMembers: 20}, true)
	if len(res.Packs) < 2 {
		t.Fatalf("the scenario must span packs: %v", res.Packs)
	}
	before := w.tree()
	rs := NewResolver(w.s, w.k)
	for _, it := range res.Items {
		for _, ref := range []string{seqRef(it), it.Identity} {
			got, err := rs.Item(ctx(), ref)
			if err != nil {
				t.Fatalf("%s: %v", ref, err)
			}
			if got.ItemRevision != it.ItemRevision || got.Rel != ItemRel(Identity{Kind: it.Kind, FD: it.FD, ID: it.ID}, it.ItemRevision) {
				t.Errorf("%s: %+v", ref, got)
			}
			l, err := rs.Locate(ctx(), got)
			if err != nil {
				t.Fatalf("%s: %v", ref, err)
			}
			if len(l.Files) != len(it.Files) {
				t.Errorf("%s: %d files", ref, len(l.Files))
			}
			readAll(t, rs, l)
		}
	}
	// the superseded consumed contract snapshot and the finalization are readable by identity and revision
	l := locate(t, rs, "sdd:"+testFD+"/"+sdd1)
	for _, p := range []string{"fd/" + testFD + "/sdd/SDD-001/finalization.json", "fd/" + testFD + "/sdd/SDD-001/attempts/a-1/contract/SDD-001.json"} {
		if _, err := rs.ReadFile(ctx(), l, p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	// a file outside the item
	_, err := rs.ReadFile(ctx(), l, "fd/"+testFD+"/FD-3fa2.md")
	ruleIs(t, err, "path_not_in_item")
	if w.tree() != before {
		t.Error("a read wrote")
	}
	// the active files are gone: the read is served by the archive only
	if exists(w.root, ".forgia/fd/"+testFD+"/sdd/SDD-001/finalization.json") {
		t.Error("prune did not remove the files")
	}
	if len(rs.Warnings()) != 0 {
		t.Errorf("warnings %+v", rs.Warnings())
	}
	// ResolveView keys
	v := ResolveView(l, rs.Warnings())
	for _, k := range []string{"identity", "item_revision", "kind", "id", "fd", "sequence", "terminal", "contract_revision", "archived_at", "files", "warnings"} {
		if _, ok := v[k]; !ok {
			t.Errorf("view key %s missing", k)
		}
	}
	lv := ResolveView(locate(t, rs, "fd:"+testFD), nil)
	if _, ok := lv["fd"]; ok {
		t.Error("an fd item view carries fd")
	}
}

func locate(t *testing.T, rs *Resolver, ref string) *Located {
	t.Helper()
	it, err := rs.Item(ctx(), ref)
	if err != nil {
		t.Fatal(err)
	}
	l, err := rs.Locate(ctx(), it)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestResolveNotFoundAndBadRefs(t *testing.T) {
	w, res := archivedWorld(t, Limits{}, true)
	rs := NewResolver(w.s, w.k)
	for _, ref := range []string{"sdd:FD-3fa2/SDD-009", "fd:FD-9999", "legacy-fd:FD-0099", "sdd:FD-3fa2/SDD-001@" + hex64('e')} {
		_, err := rs.Item(ctx(), ref)
		ruleIs(t, err, "item_not_found")
		if vault.CodeOf(err) != vault.CodeInvalidInput {
			t.Errorf("%s: code %s", ref, vault.CodeOf(err))
		}
	}
	for _, ref := range []string{"nonsense", "sdd:FD-3fa2", "fd:FD-3fa2@abc"} {
		_, err := rs.Item(ctx(), ref)
		if err == nil {
			t.Errorf("%s accepted", ref)
		} else if r, ok := RuleOf(err); ok {
			t.Errorf("%s: a syntax error carries rule %s", ref, r)
		}
	}
	_ = res
}

func TestReadFileRechecksPolicy(t *testing.T) {
	w, _ := archivedWorld(t, Limits{}, true)
	rs := NewResolver(w.s, w.k)
	l := locate(t, rs, "sdd:"+testFD+"/"+sdd1)
	setReadDeny(t, w.root, "**/finalization.json")
	_, err := rs.ReadFile(ctx(), l, "fd/"+testFD+"/sdd/SDD-001/finalization.json")
	if vault.CodeOf(err) != vault.CodePolicyDenied {
		t.Errorf("want policy_denied, got %v", err)
	}
	if _, err := rs.ReadFile(ctx(), l, "fd/"+testFD+"/sdd/SDD-001/SDD-001.json"); err != nil {
		t.Errorf("an allowed file is refused: %v", err)
	}
}

// copyPack publishes a second pack holding the same members as pack (a new
// name, its own index): the shape of a repack target.
func copyPack(t *testing.T, w *world, pack string) string {
	t.Helper()
	data := readFile(t, w.root, PackRel(pack))
	name := w.nextPack()
	plantPackFile(t, w, name, data)
	src, err := LoadIndexes(ctx(), w.s, w.k)
	w.must(err)
	ix, ok := src.Pack(pack)
	if !ok {
		t.Fatal("no index")
	}
	n, err := NewPackIndex(name, ix.PackSHA256, ix.PackSize, ix.Txn, ix.CreatedAt, ix.Members)
	w.must(err)
	plantIndex(t, w, n)
	return name
}

func TestPackSkippedWithWarningWhileASecondPackHoldsTheDigests(t *testing.T) {
	type breakFn func(t *testing.T, w *world, pack string)
	cases := map[string]breakFn{
		"missing":     func(t *testing.T, w *world, pack string) { w.must(os.Remove(w.abs(PackRel(pack)))) },
		"truncated":   func(t *testing.T, w *world, pack string) { cut(t, w, pack, 100) },
		"to zero":     func(t *testing.T, w *world, pack string) { cut(t, w, pack, 0) },
		"digest":      func(t *testing.T, w *world, pack string) { w.flipByte(PackRel(pack), 40) },
		"digest last": func(t *testing.T, w *world, pack string) { w.flipByte(PackRel(pack), -1) },
	}
	for name, brk := range cases {
		t.Run(name, func(t *testing.T) {
			w, res := archivedWorld(t, Limits{}, true)
			second := copyPack(t, w, res.Packs[0])
			brk(t, w, res.Packs[0])
			rs := NewResolver(w.s, w.k)
			l := locate(t, rs, "sdd:"+testFD+"/"+sdd1)
			readAll(t, rs, l)
			for _, f := range l.Files {
				if f.Pack != second {
					t.Fatalf("%s served by %s, want %s", f.LogicalPath, f.Pack, second)
				}
			}
			wantRule := "pack_mismatch"
			if name == "missing" {
				wantRule = "pack_missing"
			}
			if !hasRule(rs.Warnings(), wantRule) {
				t.Errorf("warnings %+v, want %s", rs.Warnings(), wantRule)
			}
		})
	}
}

func cut(t *testing.T, w *world, pack string, n int) {
	t.Helper()
	b := readFile(t, w.root, PackRel(pack))
	if n > len(b) {
		n = len(b) / 2
	}
	w.must(os.WriteFile(w.abs(PackRel(pack)), b[:n], 0o644))
}

func TestItemUnresolvedListsMissingPaths(t *testing.T) {
	w, res := archivedWorld(t, Limits{}, true)
	w.must(os.Remove(w.abs(PackRel(res.Packs[0]))))
	rs := NewResolver(w.s, w.k)
	it, err := rs.Item(ctx(), "sdd:"+testFD+"/"+sdd1)
	w.must(err)
	_, err = rs.Locate(ctx(), it)
	ruleIs(t, err, "item_unresolved")
	var ae *Error
	if !asError(err, &ae) || len(ae.Issues) != len(it.Files) {
		t.Fatalf("issues %v", err)
	}
	for _, is := range ae.Issues {
		if is.Rule != "item_unresolved" || !strings.HasPrefix(is.Path, ".forgia/fd/"+testFD) {
			t.Errorf("%+v", is)
		}
	}
	if !hasRule(rs.Warnings(), "pack_missing") {
		t.Errorf("warnings %+v", rs.Warnings())
	}
}

func TestResolverHashesEachPackOnceAndTakesNoLocks(t *testing.T) {
	r := &rec{}
	w, res := archivedWorld(t, Limits{MaxMembers: 20}, true)
	w.k.Trace = r.trace
	rs := NewResolver(w.s, w.k)
	for i := 0; i < 100; i++ {
		it := res.Items[i%len(res.Items)]
		l := locate(t, rs, seqRef(it))
		if _, err := rs.ReadFile(ctx(), l, l.Files[0].LogicalPath); err != nil {
			t.Fatal(err)
		}
	}
	hashes := map[string]int{}
	for _, e := range r.events {
		switch e.Op {
		case "vault.begin", "archive.begin":
			t.Fatalf("resolution took a lock: %+v", e)
		case "hash":
			hashes[e.Path]++
		}
	}
	for _, p := range res.Packs {
		if hashes[PackRel(p)] != 1 {
			t.Errorf("pack %s hashed %d times", p, hashes[PackRel(p)])
		}
	}
	if rs.loads != 1 {
		t.Errorf("index set loaded %d times", rs.loads)
	}
}

func TestRetiredPackUnderALiveResolver(t *testing.T) {
	w, res := archivedWorld(t, Limits{}, true)
	second := copyPack(t, w, res.Packs[0])
	rs := NewResolver(w.s, w.k)
	l := locate(t, rs, "sdd:"+testFD+"/"+sdd1)
	if l.Files[0].Pack != res.Packs[0] {
		t.Fatalf("served by %s", l.Files[0].Pack)
	}
	readAll(t, rs, l)
	retireForTest(t, w, res.Packs[0])
	if exists(w.root, PackRel(res.Packs[0])) || exists(w.root, IndexRel(res.Packs[0])) {
		t.Fatal("not retired")
	}
	before := rs.loads
	b, err := rs.ReadFile(ctx(), l, l.Files[0].LogicalPath)
	if err != nil || sha(b) != l.Files[0].SHA256 {
		t.Fatalf("read after retire: %v", err)
	}
	if rs.loads != before+1 {
		t.Errorf("reloads %d", rs.loads-before)
	}
	nl := locate(t, rs, "sdd:"+testFD+"/"+sdd1)
	if nl.Files[0].Pack != second {
		t.Errorf("served by %s after the reload", nl.Files[0].Pack)
	}
	// with no second pack the read fails item_unresolved after exactly one reload
	w2, res2 := archivedWorld(t, Limits{}, true)
	rs2 := NewResolver(w2.s, w2.k)
	l2 := locate(t, rs2, "sdd:"+testFD+"/"+sdd1)
	retireForTest(t, w2, res2.Packs[0])
	before = rs2.loads
	_, err = rs2.ReadFile(ctx(), l2, l2.Files[0].LogicalPath)
	ruleIs(t, err, "item_unresolved")
	if rs2.loads != before+1 {
		t.Errorf("reloads %d, want exactly 1", rs2.loads-before)
	}
}

// ---- the corruption suite (read side): packs and indexes ----

func tamperIndex(t *testing.T, w *world, pack string, mutate func(d map[string]any)) {
	t.Helper()
	b := readFile(t, w.root, IndexRel(pack))
	var d map[string]any
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	mutate(d)
	nb, _ := json.Marshal(d)
	w.must(os.WriteFile(w.abs(IndexRel(pack)), nb, 0o644))
}

func members(d map[string]any) []any { return d["members"].([]any) }

// uniqueMember returns the index of the member of the SDD whose content no
// other member shares (its decision record), so tampering with the index
// entry cannot be masked by an equal digest elsewhere (decision 13).
func uniqueMember(t *testing.T, d map[string]any) int {
	t.Helper()
	for i, m := range members(d) {
		if strings.HasSuffix(m.(map[string]any)["logical_path"].(string), "sdd/SDD-001/attempts/a-1/decision.json") {
			return i
		}
	}
	t.Fatal("no decision member")
	return -1
}

type corruptCase struct {
	name      string
	apply     func(t *testing.T, w *world, pack string)
	resolve   string // rule of Locate (empty: resolves)
	readRule  string // rule of ReadFile when Locate succeeds
	deep      string // rule reported by Verify{Deep}
	warn      string // warning collected by the resolver
	notDeepOK bool
}

func TestCorruptionPacksAndIndexes(t *testing.T) {
	cases := []corruptCase{
		{name: "pack truncated at 1 byte", apply: func(t *testing.T, w *world, p string) { cut(t, w, p, 1) }, resolve: "item_unresolved", deep: "pack_mismatch", warn: "pack_mismatch"},
		{name: "pack truncated at 100", apply: func(t *testing.T, w *world, p string) { cut(t, w, p, 100) }, resolve: "item_unresolved", deep: "pack_mismatch", warn: "pack_mismatch"},
		{name: "pack truncated at a third", apply: func(t *testing.T, w *world, p string) { cut(t, w, p, 1<<30) }, resolve: "item_unresolved", deep: "pack_mismatch", warn: "pack_mismatch"},
		{name: "pack truncated in the central directory", apply: func(t *testing.T, w *world, p string) {
			b := readFile(t, w.root, PackRel(p))
			w.must(os.WriteFile(w.abs(PackRel(p)), b[:len(b)-30], 0o644))
		}, resolve: "item_unresolved", deep: "pack_mismatch", warn: "pack_mismatch"},
		{name: "pack truncated by one byte", apply: func(t *testing.T, w *world, p string) {
			b := readFile(t, w.root, PackRel(p))
			w.must(os.WriteFile(w.abs(PackRel(p)), b[:len(b)-1], 0o644))
		}, resolve: "item_unresolved", deep: "pack_mismatch", warn: "pack_mismatch"},
		{name: "pack truncated to zero", apply: func(t *testing.T, w *world, p string) { cut(t, w, p, 0) }, resolve: "item_unresolved", deep: "pack_mismatch", warn: "pack_mismatch"},
		{name: "pack smaller than the index says", apply: func(t *testing.T, w *world, p string) {
			tamperIndex(t, w, p, func(d map[string]any) { d["pack_size"] = d["pack_size"].(float64) + 10 })
		}, resolve: "item_unresolved", deep: "pack_mismatch", warn: "pack_mismatch"},
		{name: "one byte of a member flipped", apply: func(t *testing.T, w *world, p string) { w.flipByte(PackRel(p), 60) }, resolve: "item_unresolved", deep: "pack_mismatch", warn: "pack_mismatch"},
		{name: "pack missing", apply: func(t *testing.T, w *world, p string) { w.must(os.Remove(w.abs(PackRel(p)))) }, resolve: "item_unresolved", deep: "index_without_pack", warn: "pack_missing"},
		{name: "index member digest changed", apply: func(t *testing.T, w *world, p string) {
			tamperIndex(t, w, p, func(d map[string]any) { members(d)[uniqueMember(t, d)].(map[string]any)["sha256"] = hex64('f') })
		}, resolve: "item_unresolved", deep: "pack_members_mismatch"},
		{name: "index member size changed", apply: func(t *testing.T, w *world, p string) {
			tamperIndex(t, w, p, func(d map[string]any) { members(d)[uniqueMember(t, d)].(map[string]any)["size"] = 1 })
		}, resolve: "item_unresolved", deep: "pack_members_mismatch"},
		{name: "index pack_sha256 changed", apply: func(t *testing.T, w *world, p string) {
			tamperIndex(t, w, p, func(d map[string]any) { d["pack_sha256"] = hex64('f') })
		}, resolve: "item_unresolved", deep: "pack_mismatch", warn: "pack_mismatch"},
		{name: "index pack_size changed", apply: func(t *testing.T, w *world, p string) {
			tamperIndex(t, w, p, func(d map[string]any) { d["pack_size"] = 12345 })
		}, resolve: "item_unresolved", deep: "pack_mismatch", warn: "pack_mismatch"},
		{name: "index with an extra member", apply: func(t *testing.T, w *world, p string) {
			tamperIndex(t, w, p, func(d map[string]any) {
				d["members"] = append(members(d), map[string]any{"member": hex64('f') + "/zzz", "logical_path": "zzz", "sha256": hex64('f'), "size": 1})
			})
		}, deep: "pack_members_mismatch"},
		{name: "index with a missing member", apply: func(t *testing.T, w *world, p string) {
			tamperIndex(t, w, p, func(d map[string]any) {
				i := uniqueMember(t, d)
				m := members(d)
				d["members"] = append(append([]any{}, m[:i]...), m[i+1:]...)
			})
		}, resolve: "item_unresolved", deep: "pack_members_mismatch"},
		{name: "index not sorted", apply: func(t *testing.T, w *world, p string) {
			tamperIndex(t, w, p, func(d map[string]any) { m := members(d); m[0], m[1] = m[1], m[0] })
		}, resolve: "item_unresolved", deep: "index_invalid", warn: "index_invalid"},
		{name: "index invalid JSON", apply: func(t *testing.T, w *world, p string) {
			w.must(os.WriteFile(w.abs(IndexRel(p)), []byte("{broken"), 0o644))
		}, resolve: "item_unresolved", deep: "index_invalid", warn: "index_invalid"},
		{name: "index schema invalid", apply: func(t *testing.T, w *world, p string) {
			tamperIndex(t, w, p, func(d map[string]any) { delete(d, "txn") })
		}, resolve: "item_unresolved", deep: "index_invalid", warn: "index_invalid"},
		{name: "index names another pack", apply: func(t *testing.T, w *world, p string) {
			tamperIndex(t, w, p, func(d map[string]any) { d["pack"] = "pack-20261205-ffffffff" })
		}, resolve: "item_unresolved", deep: "index_invalid", warn: "index_invalid"},
		{name: "index member name does not match its logical path", apply: func(t *testing.T, w *world, p string) {
			tamperIndex(t, w, p, func(d map[string]any) { members(d)[0].(map[string]any)["logical_path"] = "other/path" })
		}, resolve: "item_unresolved", deep: "index_invalid", warn: "index_invalid"},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			w, res := archivedWorld(t, Limits{}, true)
			c.apply(t, w, res.Packs[0])
			before := treeDigestSkip(t, w.root, archiveLock)
			rs := NewResolver(w.s, w.k)
			it, err := rs.Item(ctx(), "sdd:"+testFD+"/"+sdd1)
			w.must(err)
			l, lerr := rs.Locate(ctx(), it)
			switch {
			case c.resolve != "":
				ruleIs(t, lerr, c.resolve)
			case lerr != nil:
				t.Fatalf("locate: %v", lerr)
			case c.readRule != "":
				_, err := rs.ReadFile(ctx(), l, l.Files[0].LogicalPath)
				ruleIs(t, err, c.readRule)
			}
			if c.warn != "" && !hasRule(rs.Warnings(), c.warn) {
				t.Errorf("warnings %+v, want %s", rs.Warnings(), c.warn)
			}
			rep, err := Verify(ctx(), w.s, w.k, VerifyRequest{Deep: true})
			w.must(err)
			if rep.Verified || !hasRule(rep.Issues, c.deep) {
				t.Errorf("deep verify: verified=%v issues %+v, want %s", rep.Verified, rep.Issues, c.deep)
			}
			// nothing was written by any of the reads (the archive lock file may be created by the first Verify)
			if treeDigestSkip(t, w.root, archiveLock) != before {
				t.Errorf("the tree changed")
			}
		})
	}
}

// A member whose CRC is consistent but whose content differs from the recorded
// digest: only the SHA-256 differs. The index and the pack digest are correct
// for the tampered pack, so only the member digest check can catch it.
func TestCRCConsistentSubstitution(t *testing.T) {
	w, res := archivedWorld(t, Limits{}, true)
	it := res.Items[0] // SDD-001
	f := it.Files[0]
	evil := []byte(strings.Repeat("evil ", 10))
	member := memberName(it.ItemRevision, f.LogicalPath)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, x := range it.Files {
		data := evil
		if x.LogicalPath != f.LogicalPath {
			data = []byte(strings.Repeat("y", int(x.Size)))
		}
		fh := &zip.FileHeader{Name: memberName(it.ItemRevision, x.LogicalPath), Method: zip.Store, Modified: modTime}
		fh.SetMode(0o644)
		out, err := zw.CreateHeader(fh)
		w.must(err)
		_, err = out.Write(data)
		w.must(err)
	}
	w.must(zw.Close())
	data := buf.Bytes()
	// replace the pack and its index so the pack digest and size are right for the tampered file
	pack := res.Packs[0]
	w.must(os.WriteFile(w.abs(PackRel(pack)), data, 0o644))
	tamperIndex(t, w, pack, func(d map[string]any) {
		d["pack_sha256"] = sha(data)
		d["pack_size"] = len(data)
		var keep []any
		for _, m := range members(d) {
			if strings.HasPrefix(m.(map[string]any)["member"].(string), it.ItemRevision+"/") {
				keep = append(keep, m)
			}
		}
		d["members"] = keep
	})
	before := w.tree()
	rs := NewResolver(w.s, w.k)
	l := locate(t, rs, seqRef(it))
	var got string
	for _, lf := range l.Files {
		if lf.Member == member {
			got = lf.Member
		}
	}
	if got == "" {
		t.Fatal("member not located")
	}
	_, err := rs.ReadFile(ctx(), l, f.LogicalPath)
	ruleIs(t, err, "member_mismatch")
	if w.tree() != before {
		t.Error("a read wrote")
	}
}

func TestResolveSortsAndPrefersOwnMember(t *testing.T) {
	// two items of different identities share a file digest: each resolves to its own member name
	w := newWorld(t)
	w.closedFD()
	res := buildArchive(t, w, archiveSpec{Items: []Identity{w.idSDD(sdd1), w.idSDD(sdd2), w.idFD()}, Prune: true})
	rs := NewResolver(w.s, w.k)
	for _, it := range res.Items {
		l := locate(t, rs, seqRef(it))
		for _, f := range l.Files {
			if f.Member != memberName(it.ItemRevision, f.LogicalPath) {
				t.Errorf("%s: member %s", f.LogicalPath, f.Member)
			}
		}
	}
	names := []string{}
	for _, p := range res.Packs {
		names = append(names, p)
	}
	if !sort.StringsAreSorted(names) {
		t.Error("pack names are not in order")
	}
}
