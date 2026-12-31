package steering

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/forgia-labs/forgia/internal/contract"
)

func TestSteeringViewMatchesConsumerFixture(t *testing.T) {
	type state struct {
		Value contract.SteeringResolved `json:"value"`
	}
	var expected struct {
		Resolved struct {
			Base state `json:"base"`
			None state `json:"none"`
		} `json:"resolved"`
	}
	raw := read(t, ".", "../contract/testdata/steering/resolved-pcb.json")
	if err := json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	view := View{}
	empty, _ := newVault(t)
	unselected, err := view.Resolved(t.Context(), empty)
	if err != nil || !reflect.DeepEqual(unselected, expected.Resolved.None.Value) {
		t.Fatalf("unselected vault: %+v, %v", unselected, err)
	}

	selected, root := active(t)
	observed, err := view.Resolved(t.Context(), selected)
	if err != nil {
		t.Fatal(err)
	}
	// The draft fixture predates the archive digest in pins.json. Check the
	// current revision against the actual pin bytes and compare every field.
	compatible := expected.Resolved.Base.Value
	compatible.PinsRevision = sum(read(t, root, pinsFile))
	if !reflect.DeepEqual(observed, compatible) {
		t.Fatalf("resolved selection: got %+v, want %+v", observed, compatible)
	}
}
