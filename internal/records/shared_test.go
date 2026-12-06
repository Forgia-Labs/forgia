package records

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
)

func readSchemaDoc(t testing.TB, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile("../../schemas/v1/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// The shared definitions are repeated in each file and must be byte-identical.
func TestSharedDefsAreByteIdentical(t *testing.T) {
	first := map[string]string{}
	count := map[string]int{}
	for _, k := range Kinds {
		doc := readSchemaDoc(t, k.SchemaFile())
		if doc["$id"] != contract.SchemaIDPrefix+k.SchemaFile() {
			t.Errorf("%s: $id %v", k, doc["$id"])
		}
		defs := doc["$defs"].(map[string]any)
		for name, v := range defs {
			if name == "payload" {
				continue
			}
			b, _ := json.Marshal(v)
			count[name]++
			if prev, ok := first[name]; ok && prev != string(b) {
				t.Errorf("def %s differs between files", name)
			}
			first[name] = string(b)
		}
		for _, must := range []string{"fdId", "sddId", "time"} {
			if _, ok := defs[must]; !ok {
				t.Errorf("%s: def %s missing", k, must)
			}
		}
		if _, ok := defs["actor"]; ok {
			t.Errorf("%s redeclares actor", k)
		}
	}
	if count["sha256"] < 4 || count["text"] < 2 {
		t.Errorf("unexpected def usage: %v", count)
	}
}

// Parity: the actor definition and the issue mapping behave the same through
// records.Schemas and contract.Validator.
func TestActorParityWithContractValidator(t *testing.T) {
	cv, err := contract.NewValidator(os.DirFS("../../schemas/v1"))
	if err != nil {
		t.Fatal(err)
	}
	sc := testSchemas(t)
	actors := []obj{
		{"kind": "agent", "name": "ok"},
		{"kind": "human", "name": "ok", "model": "m", "harness": "h", "session": "s"},
		{"kind": "robot", "name": "ok"},
		{"kind": "agent"},
		{"kind": "agent", "name": " lead"},
		{"kind": "agent", "name": "trail "},
		{"kind": "agent", "name": "a\tb"},
		{"kind": "agent", "name": ""},
		{"kind": "agent", "name": "x", "extra": 1},
		{"kind": "agent", "name": "x", "model": ""},
		{"kind": "agent", "name": "x", "session": "a\nb"},
		{"kind": "service", "name": string(make([]byte, 129))},
		{"kind": 1, "name": "x"},
		{"name": "x"},
	}
	for i, a := range actors {
		lc := clone(lifecycleDocForActor(a))
		cIssues := cv.Validate(contract.SchemaLifecycle, mustMarshal(t, lc))
		rec := validRecord(KindDecision)
		rec["payload"].(obj)["actor"] = a
		rIssues := sc.ValidateRecord(KindDecision, mustMarshal(t, rec))
		norm := func(is []contract.Issue, prefix string) []string {
			var out []string
			for _, x := range is {
				if len(x.Pointer) >= len(prefix) && x.Pointer[:len(prefix)] == prefix {
					out = append(out, x.Pointer[len(prefix):]+"|"+x.Message)
				}
			}
			return out
		}
		a1, a2 := norm(cIssues, "/history/0/actor"), norm(rIssues, "/payload/actor")
		if len(a1) != len(a2) {
			t.Errorf("case %d (%v): contract %v vs records %v", i, a, a1, a2)
			continue
		}
		for j := range a1 {
			if a1[j] != a2[j] {
				t.Errorf("case %d: %q vs %q", i, a1[j], a2[j])
			}
		}
	}
	// the shared mapping: a pattern message never echoes the value, an unknown
	// property is named alike
	bad := validRecord(KindDecision)
	bad["payload"].(obj)["attempt"] = "BAD VALUE"
	is := sc.ValidateRecord(KindDecision, mustMarshal(t, bad))
	if len(is) == 0 || containsStr(is[0].Message, "BAD VALUE") {
		t.Errorf("pattern message echoes the value: %+v", is)
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func lifecycleDocForActor(a obj) obj {
	return obj{
		"schema": contract.SchemaLifecycle, "kind": "fd", "fd": "FD-3fa2", "status": "planned",
		"history": list(obj{"at": "2026-12-05T10:00:00Z", "from": nil, "to": "planned", "actor": a, "contract_revision": hex64('a')}),
	}
}
