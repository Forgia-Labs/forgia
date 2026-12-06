package archive

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// worstPath builds a unique logical path of exactly 240 bytes.
func worstPath(i int, wide bool) string {
	if wide {
		return string(rune(0x20000+i)) + strings.Repeat("😀", 59)
	}
	p := fmt.Sprintf("%04d", i)
	return p + strings.Repeat("x", 240-len(p))
}

// N-F: the worst-case pack index serializes to exactly the derived size.
func TestWorstCaseIndexSize(t *testing.T) {
	sc := testSchemas(t)
	rev := hex64('a')
	for _, wide := range []bool{false, true} {
		var members []MemberRef
		sum := 0
		for i := 0; i < 2000; i++ {
			p := worstPath(i, wide)
			if len(p) != 240 {
				t.Fatalf("path %d has %d bytes", i, len(p))
			}
			size := int64(33554432)
			members = append(members, MemberRef{Member: rev + "/" + p, LogicalPath: p, SHA256: hex64('c'), Size: size})
			sum += 181 + 2*len(p) + len(strconv.FormatInt(size, 10))
		}
		ix, err := NewPackIndex(pk1, hex64('d'), 1<<30, txn1, tm, members)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := MarshalIndex(ix)
		if err != nil {
			t.Fatal(err)
		}
		prefix := `{"created_at":"` + tm + `","members":[`
		suffix := `],"pack":"` + pk1 + `","pack_sha256":"` + hex64('d') + `","pack_size":1073741824,"schema":"forgia.pack-index/v1","txn":"` + txn1 + `"}` + "\n"
		want := len(prefix) + sum - 1 + len(suffix)
		if len(doc) != want {
			t.Errorf("wide=%v: size %d, want %d", wide, len(doc), want)
		}
		if len(doc) > 1_340_000 || len(doc) >= maxStoredDoc {
			t.Errorf("wide=%v: %d bytes", wide, len(doc))
		}
		if hdr := len(prefix) + len(suffix) - 1; hdr >= 2000 {
			t.Errorf("header %d", hdr)
		}
		if _, err := ParseIndex(sc, pk1, doc); err != nil {
			t.Errorf("wide=%v: the worst-case index does not parse: %v", wide, err)
		}
	}
}

func TestIndexTooManyAndTooLarge(t *testing.T) {
	var members []MemberRef
	for i := 0; i < 2001; i++ {
		p := fmt.Sprintf("f%04d", i)
		members = append(members, MemberRef{Member: hex64('a') + "/" + p, LogicalPath: p, SHA256: hex64('c'), Size: 1})
	}
	if _, err := NewPackIndex(pk1, hex64('d'), 10, txn1, tm, members[:2000]); err != nil {
		t.Errorf("2000 members refused: %v", err)
	}
	_, err := NewPackIndex(pk1, hex64('d'), 10, txn1, tm, members)
	ruleIs(t, err, "zip_too_many")
}
