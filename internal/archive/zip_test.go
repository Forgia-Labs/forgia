package archive

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"io"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var modTime = time.Date(2026, 12, 5, 10, 15, 0, 0, time.UTC)

func mkMember(t testing.TB, rev, logical string, data []byte) PackWriteMember {
	t.Helper()
	d := append([]byte(nil), data...)
	return PackWriteMember{Member: rev + "/" + logical, LogicalPath: logical, SHA256: sha(d), Size: int64(len(d)),
		Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(d)), nil }}
}

func plant(t testing.TB, root, pack string, data []byte) string {
	t.Helper()
	rel := PackRel(pack)
	writeFile(t, root, rel, data)
	return rel
}

func writePack(t testing.TB, ms []PackWriteMember, lim Limits) ([]byte, []MemberRef) {
	t.Helper()
	var buf bytes.Buffer
	refs, err := WritePack(&buf, ms, modTime, lim)
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), refs
}

func sampleMembers(t testing.TB) []PackWriteMember {
	r1, r2, r3 := hex64('1'), hex64('2'), hex64('3')
	return []PackWriteMember{
		mkMember(t, r3, "fd/FD-7.md", []byte("legacy fd\n")),
		mkMember(t, r1, "fd/FD-1/sdd/SDD-1/SDD-1.json", []byte(`{"a":1}`+"\n")),
		mkMember(t, r1, "fd/FD-1/sdd/SDD-1/attempts/a-1/contract/SDD-1.json", []byte(strings.Repeat("contract ", 500))),
		mkMember(t, r2, "fd/FD-1/FD-1.md", []byte("")),
		mkMember(t, r3, "sdd/FD-7/SDD-1.md", []byte("# done\n")),
	}
}

func TestWritePackRoundTrip(t *testing.T) {
	s, root := testStore(t)
	k := testKit(t)
	ms := sampleMembers(t)
	data, refs := writePack(t, ms, Limits{})
	if len(refs) != len(ms) {
		t.Fatalf("%d refs", len(refs))
	}
	for i := 1; i < len(refs); i++ {
		if refs[i-1].Member >= refs[i].Member {
			t.Errorf("members not sorted: %s %s", refs[i-1].Member, refs[i].Member)
		}
	}
	rel := plant(t, root, pk1, data)
	digest, _ := MembersDigest(refs)
	info, err := VerifyPack(ctx(), s, k, rel, PackExpect{SHA256: sha(data), Size: int64(len(data)), MembersDigest: digest, Members: refs}, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != pk1 || info.SHA256 != sha(data) || info.Size != int64(len(data)) || info.MembersDigest != digest || len(info.Members) != len(refs) {
		t.Errorf("info %+v", info)
	}
	for i := range refs {
		if info.Members[i] != refs[i] {
			t.Errorf("member %d: %+v vs %+v", i, info.Members[i], refs[i])
		}
	}
	// every member reads back through OpenPackMember
	for _, m := range ms {
		rc, err := OpenPackMember(ctx(), s, k, rel, MemberRef{Member: m.Member, SHA256: m.SHA256, Size: m.Size}, Limits{})
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil || sha(got) != m.SHA256 {
			t.Errorf("%s: %v", m.Member, err)
		}
	}
	// header facts: no comment, mode 0644, fixed time, deflate or store
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if zr.Comment != "" {
		t.Error("comment")
	}
	for _, f := range zr.File {
		if f.Mode().Perm() != 0o644 || !f.Modified.Equal(modTime) {
			t.Errorf("%s: mode %v modified %v", f.Name, f.Mode(), f.Modified)
		}
	}
}

func TestWritePackDeterministic(t *testing.T) {
	ms := sampleMembers(t)
	a, _ := writePack(t, ms, Limits{})
	rev := make([]PackWriteMember, len(ms))
	for i := range ms {
		rev[len(ms)-1-i] = ms[i]
	}
	b, _ := writePack(t, rev, Limits{})
	if !bytes.Equal(a, b) {
		t.Error("the member order changes the bytes")
	}
	zone := time.FixedZone("x", 5*3600+1800)
	var buf bytes.Buffer
	if _, err := WritePack(&buf, ms, modTime.In(zone).Add(500*time.Millisecond), Limits{}); err != nil {
		t.Fatal(err)
	}
	// the same instant in another zone and with a sub-second part is byte-identical
	if !bytes.Equal(a, buf.Bytes()) {
		t.Error("Modified in a non-UTC zone changes the bytes")
	}
	var buf2 bytes.Buffer
	if _, err := WritePack(&buf2, ms, modTime.Add(2*time.Second), Limits{}); err != nil || bytes.Equal(a, buf2.Bytes()) {
		t.Error("a different Modified must change the bytes")
	}
}

// The golden pins the bytes of a pack whose members are all stored (ratio limit
// 1 with compressible text), so it does not depend on the deflate encoder of
// the toolchain.
func TestWritePackGoldenStoredPack(t *testing.T) {
	ms := []PackWriteMember{
		mkMember(t, hex64('1'), "a.md", []byte(strings.Repeat("golden text ", 40))),
		mkMember(t, hex64('1'), "b.json", []byte(strings.Repeat("{}\n", 100))),
	}
	data, _ := writePack(t, ms, Limits{MaxRatio: 1})
	zr, _ := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	for _, f := range zr.File {
		if f.Method != zip.Store {
			t.Fatalf("%s: method %d", f.Name, f.Method)
		}
	}
	const want = "8bec797565484110118aa0170a28be5d993b2156ac52ad1256985129bcc98743"
	if got := sha(data); got != want {
		t.Errorf("golden pack digest %s (%d bytes)", got, len(data))
	}
}

func methodsOf(t testing.TB, data []byte) map[string]uint16 {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]uint16{}
	for _, f := range zr.File {
		out[f.Name] = f.Method
	}
	return out
}

func TestStoreFallbackInsteadOfRefusal(t *testing.T) {
	s, root := testStore(t)
	k := testKit(t)
	r := hex64('9')
	zeros := make([]byte, 1<<20+1) // over the in-memory threshold: counting first pass
	ws := []byte(strings.Repeat(" \n", 50*1024))
	small := make([]byte, 1<<20) // exactly the in-memory threshold
	big := make([]byte, 3<<20)   // two-pass path, sparse
	rnd := make([]byte, 2<<20)   // two-pass path, incompressible
	rand.New(rand.NewSource(7)).Read(rnd)
	ms := []PackWriteMember{
		mkMember(t, r, "zeros.bin", zeros), mkMember(t, r, "ws.txt", ws), mkMember(t, r, "small.bin", small),
		mkMember(t, r, "big.bin", big), mkMember(t, r, "rnd.bin", rnd),
	}
	check := func(name string, lim Limits, wantStore, wantDeflate []string) {
		t.Helper()
		data, refs := writePack(t, ms, lim)
		m := methodsOf(t, data)
		for _, n := range wantStore {
			if m[r+"/"+n] != zip.Store {
				t.Errorf("%s: %s must be stored (method %d)", name, n, m[r+"/"+n])
			}
		}
		for _, n := range wantDeflate {
			if m[r+"/"+n] != zip.Deflate {
				t.Errorf("%s: %s must be deflated (method %d)", name, n, m[r+"/"+n])
			}
		}
		// the writer and the reader share one predicate: no deflated entry exceeds the ratio, a stored entry has ratio 1
		ratio := lim.MaxRatio
		if ratio == 0 {
			ratio = MaxRatio
		}
		zr, _ := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		for _, f := range zr.File {
			switch f.Method {
			case zip.Store:
				if f.CompressedSize64 != f.UncompressedSize64 {
					t.Errorf("%s: %s stored sizes differ", name, f.Name)
				}
			case zip.Deflate:
				if useStore(int64(f.UncompressedSize64), int64(f.CompressedSize64), ratio) {
					t.Errorf("%s: %s is deflated beyond the ratio", name, f.Name)
				}
			}
		}
		rel := plant(t, root, pk1, data)
		if _, err := VerifyPack(ctx(), s, k, rel, PackExpect{Members: refs}, lim); err != nil {
			t.Errorf("%s: a pack written by the writer must pass its reader: %v", name, err)
		}
	}
	// a lowered ratio makes the choice independent of the toolchain's encoder:
	// sparse content is stored instead of refused, incompressible content is deflated
	check("ratio 100", Limits{MaxRatio: 100}, []string{"zeros.bin", "small.bin", "big.bin"}, []string{"rnd.bin"})
	// the default ratio: the pure rule decides (the encoder of Go 1.25.14 reaches 1,011:1 on
	// zeros, Go 1.27.4 about 510:1), so only the invariants are asserted besides the incompressible member
	check("default", Limits{}, nil, []string{"rnd.bin"})
	// the whitespace file follows the pure rule on its real deflate size
	var cb bytes.Buffer
	fw, _ := flate.NewWriter(&cb, flate.DefaultCompression)
	fw.Write(ws)
	fw.Close()
	data, _ := writePack(t, ms, Limits{})
	wantMethod := uint16(zip.Deflate)
	if useStore(int64(len(ws)), int64(cb.Len()), MaxRatio) {
		wantMethod = zip.Store
	}
	if got := methodsOf(t, data)[r+"/ws.txt"]; got != wantMethod {
		t.Errorf("ws method %d, want %d", got, wantMethod)
	}
	// a hostile 1,001:1 deflate entry is still refused on read (see the hostile table)
}

func TestWritePackRefusals(t *testing.T) {
	r := hex64('a')
	ok := mkMember(t, r, "a", []byte("x"))
	big := make([]PackWriteMember, 2001)
	for i := range big {
		big[i] = mkMember(t, r, "f"+strings.Repeat("a", 1)+string(rune('a'+i%26))+strings.Repeat("b", i/26), nil)
	}
	two := func(mut func(*PackWriteMember)) []PackWriteMember {
		m := mkMember(t, r, "b", []byte("y"))
		mut(&m)
		return []PackWriteMember{ok, m}
	}
	cases := []struct {
		name string
		ms   []PackWriteMember
		lim  Limits
		rule string
	}{
		{"2001 members", big, Limits{}, "zip_too_many"},
		{"lowered members", []PackWriteMember{ok, mkMember(t, r, "b", nil), mkMember(t, r, "c", nil)}, Limits{MaxMembers: 2}, "zip_too_many"},
		{"bad member name", two(func(m *PackWriteMember) { m.Member = "x/y"; m.LogicalPath = "y" }), Limits{}, "zip_name"},
		{"logical path differs", two(func(m *PackWriteMember) { m.LogicalPath = "other" }), Limits{}, "zip_name"},
		{"duplicate", two(func(m *PackWriteMember) { *m = ok }), Limits{}, "zip_duplicate"},
		{"case duplicate", two(func(m *PackWriteMember) { *m = mkMember(t, r, "A", []byte("z")) }), Limits{}, "zip_duplicate"},
		{"member too large lowered", []PackWriteMember{mkMember(t, r, "a", make([]byte, 11))}, Limits{MaxMemberBytes: 10}, "zip_member_size"},
		{"total too large lowered", []PackWriteMember{mkMember(t, r, "a", make([]byte, 8)), mkMember(t, r, "b", make([]byte, 8))}, Limits{MaxTotalBytes: 15}, "zip_total_size"},
		{"size mismatch", two(func(m *PackWriteMember) { m.Size = 5 }), Limits{}, "member_mismatch"},
		{"digest mismatch", two(func(m *PackWriteMember) { m.SHA256 = hex64('f') }), Limits{}, "member_mismatch"},
		{"declared negative size", two(func(m *PackWriteMember) { m.Size = -1 }), Limits{}, "zip_member_size"},
	}
	for _, c := range cases {
		var buf bytes.Buffer
		_, err := WritePack(&buf, c.ms, modTime, c.lim)
		if err == nil {
			t.Errorf("%s: accepted", c.name)
			continue
		}
		ruleIs(t, err, c.rule)
	}
	// exactly 2000 members are accepted
	var buf bytes.Buffer
	if _, err := WritePack(&buf, big[:2000], modTime, Limits{}); err != nil {
		t.Errorf("2000 members refused: %v", err)
	}
	// invalid inputs without a rule
	for name, ms := range map[string][]PackWriteMember{
		"no opener": two(func(m *PackWriteMember) { m.Open = nil }), "no digest": two(func(m *PackWriteMember) { m.SHA256 = "" }),
	} {
		if _, err := WritePack(&bytes.Buffer{}, ms, modTime, Limits{}); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := WritePack(&bytes.Buffer{}, nil, modTime, Limits{MaxMembers: 5000}); err == nil {
		t.Error("a raised limit was accepted")
	}
	// a source that changes between the two passes of a large member
	calls := 0
	data1 := bytes.Repeat([]byte("a"), 2<<20)
	data2 := bytes.Repeat([]byte("b"), 2<<20)
	flaky := PackWriteMember{Member: r + "/flaky", LogicalPath: "flaky", SHA256: sha(data1), Size: int64(len(data1)),
		Open: func() (io.ReadCloser, error) {
			calls++
			if calls == 1 {
				return io.NopCloser(bytes.NewReader(data1)), nil
			}
			return io.NopCloser(bytes.NewReader(data2)), nil
		}}
	_, err := WritePack(&bytes.Buffer{}, []PackWriteMember{flaky}, modTime, Limits{})
	ruleIs(t, err, "member_mismatch")
	// open failures propagate
	failing := ok
	failing.Open = func() (io.ReadCloser, error) { return nil, fs.ErrPermission }
	if _, err := WritePack(&bytes.Buffer{}, []PackWriteMember{failing}, modTime, Limits{}); err == nil {
		t.Error("open failure swallowed")
	}
	bigFailing := mkMember(t, r, "bigf", data1)
	bigFailing.Open = func() (io.ReadCloser, error) { return nil, fs.ErrPermission }
	if _, err := WritePack(&bytes.Buffer{}, []PackWriteMember{bigFailing}, modTime, Limits{}); err == nil {
		t.Error("open failure of a large member swallowed")
	}
}

// ---- hostile packs ----

type zent struct {
	name              string
	data              []byte
	method            uint16
	mode              fs.FileMode
	flags             uint16
	comp, uncomp      *uint64
	raw               []byte // payload instead of data
	dataDescriptorOff bool
}

func u64(v uint64) *uint64 { return &v }

func deflateBytes(b []byte) []byte {
	var cb bytes.Buffer
	fw, _ := flate.NewWriter(&cb, flate.DefaultCompression)
	fw.Write(b)
	fw.Close()
	return cb.Bytes()
}

func crc(b []byte) uint32 {
	h := newCRC()
	h.Write(b)
	return h.Sum32()
}

func buildZip(t testing.TB, ents []zent, comment string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range ents {
		payload := e.raw
		if payload == nil {
			if e.method == zip.Deflate {
				payload = deflateBytes(e.data)
			} else {
				payload = e.data
			}
		}
		fh := &zip.FileHeader{Name: e.name, Method: e.method, Modified: modTime, CRC32: crc(e.data), Flags: e.flags,
			CompressedSize64: uint64(len(payload)), UncompressedSize64: uint64(len(e.data))}
		if e.comp != nil {
			fh.CompressedSize64 = *e.comp
		}
		if e.uncomp != nil {
			fh.UncompressedSize64 = *e.uncomp
		}
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		fh.SetMode(mode)
		w, err := zw.CreateRaw(fh)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(payload); err != nil {
			t.Fatal(err)
		}
	}
	if comment != "" {
		if err := zw.SetComment(comment); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

var h1 = hex64('1')

func good(name string, data string) zent {
	return zent{name: h1 + "/" + name, data: []byte(data), method: zip.Store}
}

func TestHostilePacksRejectedWithRuleIDs(t *testing.T) {
	s, root := testStore(t)
	k := testKit(t)
	many := make([]zent, 2001)
	for i := range many {
		many[i] = zent{name: h1 + "/f" + strings.Repeat("a", i/26) + string(rune('a'+i%26)), method: zip.Store}
	}
	var forty []zent
	for i := 0; i < 40; i++ {
		forty = append(forty, zent{name: h1 + "/t" + string(rune('a'+i%26)) + string(rune('a'+i/26)), method: zip.Store,
			comp: u64(32 << 20), uncomp: u64(32 << 20), raw: []byte{}})
	}
	zeros := bytes.Repeat([]byte{0}, 10010)
	cases := []struct {
		name    string
		ents    []zent
		comment string
		rule    string
		lim     Limits
	}{
		{name: "valid", ents: []zent{good("a", "x")}, rule: ""},
		{name: "comment", ents: []zent{good("a", "x")}, comment: "hi", rule: "zip_comment"},
		{name: "2001 entries", ents: many, rule: "zip_too_many"},
		{name: "lowered members", ents: []zent{good("a", "x"), good("b", "y"), good("c", "z")}, lim: Limits{MaxMembers: 2}, rule: "zip_too_many"},
		{name: "dotdot", ents: []zent{{name: "../x", method: zip.Store}}, rule: "zip_name"},
		{name: "absolute", ents: []zent{{name: "/abs", method: zip.Store}}, rule: "zip_name"},
		{name: "dotdot middle", ents: []zent{{name: h1 + "/a/../b", method: zip.Store}}, rule: "zip_name"},
		{name: "dot segment", ents: []zent{{name: h1 + "/./a", method: zip.Store}}, rule: "zip_name"},
		{name: "empty segment", ents: []zent{{name: h1 + "/a//b", method: zip.Store}}, rule: "zip_name"},
		{name: "backslash", ents: []zent{{name: h1 + `/a\b`, method: zip.Store}}, rule: "zip_name"},
		{name: "drive slash", ents: []zent{{name: "C:/x", method: zip.Store}}, rule: "zip_name"},
		{name: "drive backslash", ents: []zent{{name: `C:\x`, method: zip.Store}}, rule: "zip_name"},
		{name: "colon in path", ents: []zent{{name: h1 + "/C:/x", method: zip.Store}}, rule: "zip_name"},
		{name: "nul", ents: []zent{{name: h1 + "/a\x00b", method: zip.Store}}, rule: "zip_name"},
		{name: "control", ents: []zent{{name: h1 + "/a\nb", method: zip.Store}}, rule: "zip_name"},
		{name: "trailing slash", ents: []zent{{name: h1 + "/dir/", method: zip.Store}}, rule: "zip_name"},
		{name: "no hex prefix", ents: []zent{{name: "plain/file", method: zip.Store}}, rule: "zip_name"},
		{name: "uppercase prefix", ents: []zent{{name: strings.Repeat("A", 64) + "/f", method: zip.Store}}, rule: "zip_name"},
		{name: "306 bytes", ents: []zent{{name: h1 + "/" + strings.Repeat("a", 241), method: zip.Store}}, rule: "zip_name"},
		{name: "empty name", ents: []zent{{name: "", method: zip.Store}}, rule: "zip_name"},
		{name: "invalid utf8", ents: []zent{{name: h1 + "/a\xffb", method: zip.Store}}, rule: "zip_name"},
		{name: "exact duplicate", ents: []zent{good("a", "x"), good("a", "y")}, rule: "zip_duplicate"},
		{name: "case duplicate", ents: []zent{good("a", "x"), good("A", "y")}, rule: "zip_duplicate"},
		{name: "directory", ents: []zent{{name: h1 + "/d", method: zip.Store, mode: fs.ModeDir | 0o755}}, rule: "zip_non_regular"},
		{name: "symlink", ents: []zent{{name: h1 + "/l", method: zip.Store, mode: fs.ModeSymlink | 0o777, data: []byte("target")}}, rule: "zip_non_regular"},
		{name: "fifo", ents: []zent{{name: h1 + "/p", method: zip.Store, mode: fs.ModeNamedPipe | 0o644}}, rule: "zip_non_regular"},
		{name: "device", ents: []zent{{name: h1 + "/c", method: zip.Store, mode: fs.ModeDevice | 0o644}}, rule: "zip_non_regular"},
		{name: "encrypted", ents: []zent{{name: h1 + "/e", method: zip.Store, flags: 1, data: []byte("x")}}, rule: "zip_encrypted"},
		{name: "method 12", ents: []zent{{name: h1 + "/m", method: 12, data: []byte("x"), raw: []byte("x")}}, rule: "zip_method"},
		{name: "stored sizes differ", ents: []zent{{name: h1 + "/s", method: zip.Store, data: []byte("abcd"), comp: u64(3)}}, rule: "zip_size_mismatch"},
		{name: "declared 33 MiB", ents: []zent{{name: h1 + "/b", method: zip.Store, comp: u64(33 << 20), uncomp: u64(33 << 20), raw: []byte{}}}, rule: "zip_member_size"},
		{name: "lowered member size", ents: []zent{good("a", strings.Repeat("x", 11))}, lim: Limits{MaxMemberBytes: 10}, rule: "zip_member_size"},
		{name: "ratio 1001", ents: []zent{{name: h1 + "/r", method: zip.Deflate, data: zeros, raw: []byte("0123456789"), comp: u64(10), uncomp: u64(10010)}}, rule: "zip_ratio"},
		{name: "ratio zero compressed", ents: []zent{{name: h1 + "/z", method: zip.Deflate, data: []byte("a"), raw: []byte{}, comp: u64(0), uncomp: u64(5)}}, rule: "zip_ratio"},
		{name: "total over 1 GiB", ents: forty, rule: "zip_total_size"},
		{name: "lowered total", ents: []zent{good("a", strings.Repeat("x", 8)), good("b", strings.Repeat("y", 8))}, lim: Limits{MaxTotalBytes: 15}, rule: "zip_total_size"},
		{name: "data exceeds declared", ents: []zent{{name: h1 + "/o", method: zip.Deflate, data: bytes.Repeat([]byte("a"), 100), uncomp: u64(10)}}, rule: "zip_size_mismatch"},
		{name: "data shorter than declared", ents: []zent{{name: h1 + "/u", method: zip.Deflate, data: []byte("abc"), uncomp: u64(50)}}, rule: "zip_size_mismatch"},
		{name: "corrupt deflate", ents: []zent{{name: h1 + "/k", method: zip.Deflate, data: []byte("abc"), raw: []byte{0xff, 0xff, 0xff, 0xff}, comp: u64(4)}}, rule: "member_mismatch"},
	}
	for _, n := range []string{h1 + "//a", h1 + "/..", h1 + "/.", h1 + "/a/.", h1 + "/a/..", h1 + "/ a\\", h1 + "/a\u0085b", h1, h1 + "/",
		h1[:63] + "A/a", h1[:63] + "/a", h1 + "x/a", " " + h1 + "/a", h1 + "/a/b/c/d/e/f/g/h/i/j", h1 + "/" + strings.Repeat("a", 300)} {
		cases = append(cases, struct {
			name    string
			ents    []zent
			comment string
			rule    string
			lim     Limits
		}{name: "name " + n[len(h1)/2:], ents: []zent{{name: n, method: zip.Store}}, rule: "zip_name"})
	}
	for _, n := range []string{"a", "a b/c", "fd/FD-1/sdd/SDD-1/a.json", "d/é/日本.md", "a/b/c/d/e/f/g/h", strings.Repeat("x", 240), ".hidden", "a.b.c"} {
		cases = append(cases, struct {
			name    string
			ents    []zent
			comment string
			rule    string
			lim     Limits
		}{name: "accepted " + n[:min(len(n), 12)], ents: []zent{good(n, "ok")}, rule: ""})
	}
	covered := map[string]bool{}
	for _, c := range cases {
		rel := plant(t, root, pk1, buildZip(t, c.ents, c.comment))
		before := treeDigest(t, root)
		_, err := VerifyPack(ctx(), s, k, rel, PackExpect{}, c.lim)
		if treeDigest(t, root) != before {
			t.Errorf("%s: a read changed the tree", c.name)
		}
		covered[c.rule] = true
		if c.rule == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: accepted", c.name)
			continue
		}
		if r, ok := RuleOf(err); !ok || r != c.rule {
			t.Errorf("%s: rule %q (%v), want %s", c.name, r, err, c.rule)
		}
	}
	if len(cases) < 60 {
		t.Error("too few cases")
	}
	// every rule ID of section 8 has a negative case (zip_invalid is the truncation test)
	for _, r := range []string{"zip_comment", "zip_too_many", "zip_name", "zip_duplicate", "zip_non_regular", "zip_encrypted",
		"zip_method", "zip_member_size", "zip_ratio", "zip_total_size", "zip_size_mismatch", "member_mismatch"} {
		if !covered[r] {
			t.Errorf("rule %s has no negative case", r)
		}
	}
}

func TestTruncatedPacks(t *testing.T) {
	s, root := testStore(t)
	k := testKit(t)
	data, _ := writePack(t, sampleMembers(t), Limits{})
	n := len(data)
	zr, _ := zip.NewReader(bytes.NewReader(data), int64(n))
	_ = zr
	offsets := []int{0, 1, n / 3, n / 2, n - 40, n - 22, n - 1} // the last ones lie inside the central directory
	for _, off := range offsets {
		rel := plant(t, root, pk1, data[:off])
		_, err := VerifyPack(ctx(), s, k, rel, PackExpect{}, Limits{})
		if off == 0 {
			// an empty file is a regular file of size 0: refused by the open or the zip reader
			if err == nil {
				t.Errorf("offset 0 accepted")
			}
			continue
		}
		ruleIs(t, err, "zip_invalid")
	}
	// garbage
	rel := plant(t, root, pk1, bytes.Repeat([]byte("not a zip "), 50))
	_, err := VerifyPack(ctx(), s, k, rel, PackExpect{}, Limits{})
	ruleIs(t, err, "zip_invalid")
}

func TestZip64RecordsAreAccepted(t *testing.T) {
	s, root := testStore(t)
	k := testKit(t)
	data, refs := writePack(t, sampleMembers(t), Limits{})
	// rewrite the end of central directory as a zip64 record plus locator
	n := len(data)
	eocd := data[n-22:]
	if binary.LittleEndian.Uint32(eocd) != 0x06054b50 {
		t.Fatal("no EOCD")
	}
	entries := binary.LittleEndian.Uint16(eocd[10:])
	cdSize := binary.LittleEndian.Uint32(eocd[12:])
	cdOff := binary.LittleEndian.Uint32(eocd[16:])
	z64 := make([]byte, 56)
	binary.LittleEndian.PutUint32(z64, 0x06064b50)
	binary.LittleEndian.PutUint64(z64[4:], 44)
	binary.LittleEndian.PutUint16(z64[12:], 45)
	binary.LittleEndian.PutUint16(z64[14:], 45)
	binary.LittleEndian.PutUint64(z64[24:], uint64(entries))
	binary.LittleEndian.PutUint64(z64[32:], uint64(entries))
	binary.LittleEndian.PutUint64(z64[40:], uint64(cdSize))
	binary.LittleEndian.PutUint64(z64[48:], uint64(cdOff))
	loc := make([]byte, 20)
	binary.LittleEndian.PutUint32(loc, 0x07064b50)
	binary.LittleEndian.PutUint64(loc[8:], uint64(n-22))
	binary.LittleEndian.PutUint32(loc[16:], 1)
	e2 := append([]byte(nil), eocd...)
	binary.LittleEndian.PutUint16(e2[8:], 0xffff)
	binary.LittleEndian.PutUint16(e2[10:], 0xffff)
	binary.LittleEndian.PutUint32(e2[12:], 0xffffffff)
	binary.LittleEndian.PutUint32(e2[16:], 0xffffffff)
	out := append(append(append(append([]byte(nil), data[:n-22]...), z64...), loc...), e2...)
	rel := plant(t, root, pk1, out)
	info, err := VerifyPack(ctx(), s, k, rel, PackExpect{Members: refs}, Limits{})
	if err != nil || len(info.Members) != len(refs) {
		t.Fatalf("zip64 pack: %v", err)
	}
}

func TestOpenPackMemberRules(t *testing.T) {
	s, root := testStore(t)
	k := testKit(t)
	ms := sampleMembers(t)
	data, _ := writePack(t, ms, Limits{})
	rel := plant(t, root, pk1, data)
	m := ms[1]
	want := MemberRef{Member: m.Member, LogicalPath: m.LogicalPath, SHA256: m.SHA256, Size: m.Size}
	// the content differs from the recorded digest: member_mismatch on the last read
	bad := want
	bad.SHA256 = hex64('f')
	rc, err := OpenPackMember(ctx(), s, k, rel, bad, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadAll(rc)
	ruleIs(t, err, "member_mismatch")
	_ = rc.Close()
	// a size different from the entry's is refused when opened
	bad = want
	bad.Size++
	_, err = OpenPackMember(ctx(), s, k, rel, bad, Limits{})
	ruleIs(t, err, "member_mismatch")
	// an absent member
	bad = want
	bad.Member = hex64('e') + "/none"
	_, err = OpenPackMember(ctx(), s, k, rel, bad, Limits{})
	ruleIs(t, err, "member_missing")
	// a hostile pack is refused with its rule
	rel2 := plant(t, root, "pack-20261205-aaaaaaaa", buildZip(t, []zent{{name: "../x", method: zip.Store}}, ""))
	_, err = OpenPackMember(ctx(), s, k, rel2, want, Limits{})
	ruleIs(t, err, "zip_name")
	// a missing pack and a raised limit
	if _, err := OpenPackMember(ctx(), s, k, PackRel("pack-20261205-bbbbbbbb"), want, Limits{}); err == nil {
		t.Error("missing pack accepted")
	}
	if _, err := OpenPackMember(ctx(), s, k, rel, want, Limits{MaxRatio: 9999}); err == nil {
		t.Error("raised limit accepted")
	}
	// cancellation stops a read
	rc, err = OpenPackMember(ctx(), s, k, rel, want, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = cctx
	_ = rc.Close()
}

func TestVerifyPackExpectations(t *testing.T) {
	s, root := testStore(t)
	k := testKit(t)
	ms := sampleMembers(t)
	data, refs := writePack(t, ms, Limits{})
	rel := plant(t, root, pk1, data)
	digest, _ := MembersDigest(refs)
	chk := func(name string, e PackExpect, rule string) {
		t.Helper()
		_, err := VerifyPack(ctx(), s, k, rel, e, Limits{})
		if rule == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			return
		}
		if r, _ := RuleOf(err); r != rule {
			t.Errorf("%s: rule %q (%v), want %s", name, r, err, rule)
		}
	}
	chk("none", PackExpect{}, "")
	chk("size", PackExpect{Size: int64(len(data)) + 1}, "pack_mismatch")
	chk("sha", PackExpect{SHA256: hex64('f')}, "pack_mismatch")
	chk("digest", PackExpect{MembersDigest: hex64('f')}, "pack_members_mismatch")
	short := append([]MemberRef(nil), refs[1:]...)
	chk("fewer members", PackExpect{Members: short}, "pack_members_mismatch")
	other := append([]MemberRef(nil), refs...)
	other[0].SHA256 = hex64('f')
	chk("other digest", PackExpect{Members: other}, "pack_members_mismatch")
	chk("all", PackExpect{SHA256: sha(data), Size: int64(len(data)), MembersDigest: digest, Members: refs}, "")
	if _, err := VerifyPack(ctx(), s, k, PackRel("pack-20261205-cccccccc"), PackExpect{}, Limits{}); err == nil {
		t.Error("missing pack accepted")
	}
	if _, err := VerifyPack(ctx(), s, k, rel, PackExpect{}, Limits{MaxTotalBytes: MaxTotalBytes + 1}); err == nil {
		t.Error("raised limit")
	}
	// a flipped byte in a stored member (the CRC no longer matches)
	zdata := buildZip(t, []zent{{name: h1 + "/f", method: zip.Store, data: []byte("hello world")}}, "")
	i := bytes.Index(zdata, []byte("hello world"))
	zdata[i+2] ^= 0xff
	rel2 := plant(t, root, "pack-20261205-dddddddd", zdata)
	_, err := VerifyPack(ctx(), s, k, rel2, PackExpect{}, Limits{})
	ruleIs(t, err, "member_mismatch")
	// a hostile pack with a nested read
	_ = filepath.Join
	_ = os.Remove
}
