package archive

import (
	"encoding/json"
	"io/fs"
	"strings"
	"testing"

	forgia "github.com/forgia-labs/forgia"
)

func walkArrays(n any, ptr string, fn func(ptr string, max float64, has bool)) {
	switch m := n.(type) {
	case map[string]any:
		if m["type"] == "array" {
			mx, ok := m["maxItems"].(float64)
			fn(ptr, mx, ok)
		}
		for k, v := range m {
			walkArrays(v, ptr+"/"+k, fn)
		}
	case []any:
		for i, v := range m {
			walkArrays(v, ptr+"/"+string(rune('0'+i%10)), fn)
		}
	}
}

// The narrowing of the 002A array limit cannot silently widen: non-archive
// schemas keep 500 (bundle effective_permissions 1,000), archive files stay
// at most 2,000 on every array.
func TestArrayLimitsOverSchemasFS(t *testing.T) {
	archiveFiles := map[string]bool{}
	for _, f := range archiveSchemaFiles {
		archiveFiles[f] = true
	}
	ents, err := fs.ReadDir(forgia.SchemasFS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	seenArchive := 0
	for _, e := range ents {
		raw, err := fs.ReadFile(forgia.SchemasFS(), e.Name())
		if err != nil {
			t.Fatal(err)
		}
		var doc any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		limit := 500.0
		if archiveFiles[e.Name()] {
			limit = 2000
			seenArchive++
		}
		walkArrays(doc, "", func(ptr string, mx float64, has bool) {
			l := limit
			if e.Name() == "bundle.schema.json" && strings.Contains(ptr, "effective_permissions") {
				l = 1000
			}
			if !has || mx > l {
				t.Errorf("%s%s: array maxItems %v (present %v), limit %v", e.Name(), ptr, mx, has, l)
			}
		})
	}
	if seenArchive != 4 {
		t.Errorf("saw %d archive schemas", seenArchive)
	}
}
