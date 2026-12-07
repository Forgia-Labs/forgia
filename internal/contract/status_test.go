package contract

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/forgia-labs/forgia/internal/vault"
)

func lcStored(status, rev string) *Lifecycle {
	return &Lifecycle{Status: status, ContractRevision: rev}
}

func TestEffectiveSDD(t *testing.T) {
	const cur, old = "cur", "old"
	type tc struct {
		name  string
		lc    *Lifecycle
		setup func(*fakeDerived)
		want  string
		flags string
	}
	cases := []tc{
		{"no lifecycle reads planned", nil, nil, StatusPlanned, ""},
		{"stored planned", lcStored(StatusPlanned, ""), nil, StatusPlanned, ""},
		{"ready bound", lcStored(StatusReady, cur), nil, StatusReady, ""},
		{"ready stale binding", lcStored(StatusReady, old), nil, StatusPlanned, FlagApprovalStale},
		{"stored cancelled", lcStored(StatusCancelled, ""), nil, StatusCancelled, ""},
		{"attempts, ready bound", lcStored(StatusReady, cur), func(d *fakeDerived) { d.attempts["FD-1/SDD-1"] = true }, StatusInProgress, ""},
		{"attempts, planned", lcStored(StatusPlanned, ""), func(d *fakeDerived) { d.attempts["FD-1/SDD-1"] = true }, StatusInProgress, ""},
		{"attempts, stale ready: in-progress with the flag (O-3)", lcStored(StatusReady, old), func(d *fakeDerived) { d.attempts["FD-1/SDD-1"] = true }, StatusInProgress, FlagApprovalStale},
		{"accepted bound to the current revision", lcStored(StatusReady, cur), func(d *fakeDerived) { d.accepted["FD-1/SDD-1"] = cur; d.attempts["FD-1/SDD-1"] = true }, StatusAccepted, ""},
		{"update after acceptance returns in-progress", lcStored(StatusReady, old), func(d *fakeDerived) { d.accepted["FD-1/SDD-1"] = old; d.attempts["FD-1/SDD-1"] = true }, StatusInProgress, FlagApprovalStale},
		{"finalized wins over everything", lcStored(StatusReady, cur), func(d *fakeDerived) {
			d.finalized["FD-1/SDD-1"] = true
			d.accepted["FD-1/SDD-1"] = cur
			d.attempts["FD-1/SDD-1"] = true
		}, StatusFinalized, ""},
		{"archived finalized", nil, func(d *fakeDerived) { d.archived["sdd:FD-1/SDD-1"] = archItem{"r", StatusFinalized} }, StatusFinalized, ""},
		{"archived cancelled", lcStored(StatusReady, cur), func(d *fakeDerived) { d.archived["sdd:FD-1/SDD-1"] = archItem{"r", StatusCancelled} }, StatusCancelled, ""},
		{"archived with another terminal is ignored", lcStored(StatusReady, cur), func(d *fakeDerived) { d.archived["sdd:FD-1/SDD-1"] = archItem{"r", StatusClosed} }, StatusReady, ""},
		{"cancelled with decided attempts is cancelled, not in-progress", lcStored(StatusCancelled, ""), func(d *fakeDerived) { d.attempts["FD-1/SDD-1"] = true }, StatusCancelled, ""},
		{"cancelled beats accepted", lcStored(StatusCancelled, ""), func(d *fakeDerived) { d.accepted["FD-1/SDD-1"] = cur }, StatusCancelled, ""},
		{"finalized beats stored cancelled", lcStored(StatusCancelled, ""), func(d *fakeDerived) { d.finalized["FD-1/SDD-1"] = true }, StatusFinalized, ""},
		{"accepted for another revision does not count", lcStored(StatusPlanned, ""), func(d *fakeDerived) { d.accepted["FD-1/SDD-1"] = old }, StatusPlanned, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := newFakeDerived()
			if c.setup != nil {
				c.setup(d)
			}
			got, err := EffectiveSDD(c.lc, cur, "FD-1", "SDD-1", d)
			if err != nil {
				t.Fatal(err)
			}
			if got.Value != c.want || strings.Join(got.Flags, ",") != c.flags {
				t.Errorf("got %+v, want %s [%s]", got, c.want, c.flags)
			}
		})
	}
	t.Run("a nil Derived is StoredOnly", func(t *testing.T) {
		got, err := EffectiveSDD(lcStored(StatusReady, cur), cur, "FD-1", "SDD-1", nil)
		if err != nil || got.Value != StatusReady {
			t.Errorf("%+v %v", got, err)
		}
	})
	for _, m := range []string{"AttemptsPresent", "AcceptedFor", "Finalized", "Archived"} {
		t.Run("a failing "+m+" is an error", func(t *testing.T) {
			d := newFakeDerived()
			d.fail[m] = errDerived
			if _, err := EffectiveSDD(lcStored(StatusPlanned, ""), cur, "FD-1", "SDD-1", d); !errors.Is(err, errDerived) {
				t.Errorf("got %v", err)
			}
		})
	}
}

func st(values ...string) []SDDState {
	var out []SDDState
	for i, v := range values {
		out = append(out, SDDState{ID: "SDD-00" + string(rune('1'+i)), Planned: true, Status: Status{Value: v}})
	}
	return out
}

func TestEffectiveFD(t *testing.T) {
	const cur, old = "cur", "old"
	type tc struct {
		name   string
		lc     *Lifecycle
		states []SDDState
		setup  func(*fakeDerived)
		want   string
		flags  string
	}
	cases := []tc{
		{"no lifecycle", nil, nil, nil, StatusPlanned, ""},
		{"planned", lcStored(StatusPlanned, ""), st(StatusFinalized), nil, StatusPlanned, ""},
		{"approved bound, no SDD", lcStored(StatusApproved, cur), nil, nil, StatusApproved, ""},
		{"approved bound, planned SDDs", lcStored(StatusApproved, cur), st(StatusPlanned, StatusReady), nil, StatusApproved, ""},
		{"approved stale", lcStored(StatusApproved, old), st(StatusPlanned), nil, StatusPlanned, FlagApprovalStale},
		{"approved stale with attempts stays planned (FD text)", lcStored(StatusApproved, old), st(StatusInProgress), nil, StatusPlanned, FlagApprovalStale},
		{"in-progress by an in-progress SDD", lcStored(StatusApproved, cur), st(StatusPlanned, StatusInProgress), nil, StatusInProgress, ""},
		{"in-progress by an accepted SDD", lcStored(StatusApproved, cur), st(StatusAccepted), nil, StatusInProgress, ""},
		{"in-progress by one finalized and one planned", lcStored(StatusApproved, cur), st(StatusFinalized, StatusPlanned), nil, StatusInProgress, ""},
		{"complete: all finalized", lcStored(StatusApproved, cur), st(StatusFinalized, StatusFinalized), nil, StatusComplete, ""},
		{"complete: finalized and cancelled", lcStored(StatusApproved, cur), st(StatusFinalized, StatusCancelled), nil, StatusComplete, ""},
		{"all cancelled is not complete (decision 4)", lcStored(StatusApproved, cur), st(StatusCancelled, StatusCancelled), nil, StatusApproved, ""},
		{"empty is not complete", lcStored(StatusApproved, cur), nil, nil, StatusApproved, ""},
		{"one ready SDD blocks complete", lcStored(StatusApproved, cur), st(StatusFinalized, StatusReady), nil, StatusInProgress, ""},
		{"rejected", lcStored(StatusRejected, ""), st(StatusPlanned), nil, StatusRejected, ""},
		{"abandoned", lcStored(StatusAbandoned, ""), nil, nil, StatusAbandoned, ""},
		{"closed", lcStored(StatusClosed, ""), st(StatusFinalized), nil, StatusClosed, ""},
		{"archived fd item gives its terminal", lcStored(StatusApproved, cur), st(StatusPlanned), func(d *fakeDerived) { d.archived["fd:FD-1"] = archItem{"r", StatusClosed} }, StatusClosed, ""},
		{"archived rejected fd", nil, nil, func(d *fakeDerived) { d.archived["fd:FD-1"] = archItem{"r", StatusRejected} }, StatusRejected, ""},
		{"archived SDDs mix (finalized and cancelled) complete", lcStored(StatusApproved, cur), []SDDState{
			{ID: "SDD-001", Status: Status{Value: StatusFinalized}, ArchivedTerminal: StatusFinalized},
			{ID: "SDD-002", Status: Status{Value: StatusCancelled}, ArchivedTerminal: StatusCancelled}}, nil, StatusComplete, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := newFakeDerived()
			if c.setup != nil {
				c.setup(d)
			}
			got, err := EffectiveFD(c.lc, cur, "FD-1", c.states, d)
			if err != nil {
				t.Fatal(err)
			}
			if got.Value != c.want || strings.Join(got.Flags, ",") != c.flags {
				t.Errorf("got %+v, want %s [%s]", got, c.want, c.flags)
			}
		})
	}
	t.Run("a failing Archived is an error", func(t *testing.T) {
		d := newFakeDerived()
		d.fail["Archived"] = errDerived
		if _, err := EffectiveFD(lcStored(StatusApproved, cur), cur, "FD-1", nil, d); !errors.Is(err, errDerived) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("a nil Derived is StoredOnly", func(t *testing.T) {
		if got, err := EffectiveFD(lcStored(StatusApproved, cur), cur, "FD-1", nil, nil); err != nil || got.Value != StatusApproved {
			t.Errorf("%+v %v", got, err)
		}
	})
}

func TestStoredOnly(t *testing.T) {
	var d Derived = StoredOnly{}
	if a, err := d.AttemptsPresent("a", "b"); a || err != nil {
		t.Error("AttemptsPresent")
	}
	if a, err := d.UndecidedAttempt("a", "b"); a || err != nil {
		t.Error("UndecidedAttempt")
	}
	if a, err := d.AcceptedFor("a", "b", "c"); a || err != nil {
		t.Error("AcceptedFor")
	}
	if a, err := d.Finalized("a", "b"); a || err != nil {
		t.Error("Finalized")
	}
	if _, _, ok, err := d.Archived("x"); ok || err != nil {
		t.Error("Archived")
	}
	var _ Exempt = d // Derived satisfies Exempt structurally
	var env Env
	if env.checks() == nil || env.derived() == nil || env.validate() == nil {
		t.Error("Env defaults")
	}
}

func TestCollectSDDStates(t *testing.T) {
	ctx := context.Background()
	w := newLW(t)
	w.world()
	w.readySDD(Ref{Kind: vault.DocSDD, FD: "FD-3fa2", SDD: "SDD-001"})
	fd := w.load(fdRef)
	states := func() map[string]SDDState {
		got, err := CollectSDDStates(ctx, w.s, w.ev, fd)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]SDDState{}
		for _, s := range got {
			m[s.ID] = s
		}
		return m
	}
	m := states()
	if len(m) != 2 || m["SDD-001"].Status.Value != StatusReady || m["SDD-001"].Stored != StatusReady || !m["SDD-001"].OnDisk || !m["SDD-001"].Planned ||
		m["SDD-002"].Status.Value != StatusPlanned {
		t.Errorf("%+v", m)
	}
	// an SDD archived while its FD is active counts as finalized: remove it from disk
	w.d.attempts["FD-3fa2/SDD-002"] = true
	if m = states(); m["SDD-002"].Status.Value != StatusInProgress {
		t.Errorf("attempts: %+v", m["SDD-002"])
	}
	w.remove(sdd2Ref.Paths().Lifecycle)
	w.remove(sdd2Ref.Paths().JSON)
	w.remove(sdd2Ref.Paths().Markdown)
	w.remove(sdd2Ref.Paths().Dir)
	if m = states(); m["SDD-002"].Status.Value != StatusPlanned || m["SDD-002"].OnDisk {
		t.Errorf("missing: %+v", m["SDD-002"])
	}
	w.d.archived["sdd:FD-3fa2/SDD-002"] = archItem{hex64('7'), StatusFinalized}
	if s := states()["SDD-002"]; s.Status.Value != StatusFinalized || s.ArchivedTerminal != StatusFinalized || s.ItemRevision != hex64('7') {
		t.Errorf("archived finalized: %+v", s)
	}
	w.d.archived["sdd:FD-3fa2/SDD-002"] = archItem{hex64('8'), StatusCancelled}
	if s := states()["SDD-002"]; s.Status.Value != StatusCancelled {
		t.Errorf("archived cancelled: %+v", s)
	}
	w.d.archived["sdd:FD-3fa2/SDD-002"] = archItem{hex64('8'), StatusClosed}
	if s := states()["SDD-002"]; s.Status.Value != StatusPlanned {
		t.Errorf("archived other terminal is missing: %+v", s)
	}
	// an unloadable on-disk pair is planned unless Finalized says otherwise
	w.writeFile(sddRef.Paths().JSON, "{not json")
	if s := states()["SDD-001"]; s.Status.Value != StatusPlanned {
		t.Errorf("unloadable: %+v", s)
	}
	w.d.finalized["FD-3fa2/SDD-001"] = true
	if s := states()["SDD-001"]; s.Status.Value != StatusFinalized {
		t.Errorf("unloadable finalized: %+v", s)
	}
	// an on-disk SDD that is not planned is enumerated too
	w.writeFile(".forgia/fd/FD-3fa2/sdd/SDD-009/SDD-009.json", "{}")
	if _, ok := states()["SDD-009"]; !ok {
		t.Error("unplanned on-disk SDD is missing")
	}
	// Derived failure propagates
	w.d.fail["Finalized"] = errDerived
	if _, err := CollectSDDStates(ctx, w.s, w.ev, fd); !errors.Is(err, errDerived) {
		t.Errorf("got %v", err)
	}
	if _, err := CollectSDDStates(ctx, w.s, Env{}, fd); err == nil {
		t.Error("an Env without a validator must fail")
	}
}

// catalogFake implements decision 11 of the SDD for the tests: with several
// archived item revisions of one identity, an item with terminal finalized
// wins, otherwise the item with the greatest catalog sequence.
type catalogFake struct {
	fakeDerived
	items map[string][]catItem
}

type catItem struct {
	rev, term string
	seq       int
}

func (c *catalogFake) Archived(id string) (string, string, bool, error) {
	items := c.items[id]
	if len(items) == 0 {
		return "", "", false, nil
	}
	best := items[0]
	for _, it := range items[1:] {
		switch {
		case best.term == StatusFinalized:
		case it.term == StatusFinalized || it.seq > best.seq:
			best = it
		}
	}
	return best.rev, best.term, true, nil
}

func TestArchivedWithSeveralItemRevisions(t *testing.T) {
	c := &catalogFake{fakeDerived: *newFakeDerived(), items: map[string][]catItem{
		"sdd:FD-1/SDD-1": {{"r1", StatusFinalized, 1}, {"r2", StatusCancelled, 2}},
		"sdd:FD-1/SDD-2": {{"r3", StatusCancelled, 1}, {"r4", "closed", 2}},
		"sdd:FD-1/SDD-3": {{"r5", StatusCancelled, 3}, {"r6", StatusFinalized, 1}, {"r7", StatusCancelled, 2}},
	}}
	for id, want := range map[string][2]string{"SDD-1": {"r1", StatusFinalized}, "SDD-2": {"r4", "closed"}, "SDD-3": {"r6", StatusFinalized}} {
		rev, term, ok, _ := c.Archived("sdd:FD-1/" + id)
		if !ok || rev != want[0] || term != want[1] {
			t.Errorf("%s: %s %s", id, rev, term)
		}
	}
	// a recorded finalization is not undone by a later cancelled item
	if st, err := EffectiveSDD(nil, "x", "FD-1", "SDD-1", c); err != nil || st.Value != StatusFinalized {
		t.Errorf("%+v %v", st, err)
	}
	if st, _ := EffectiveSDD(nil, "x", "FD-1", "SDD-2", c); st.Value != StatusPlanned {
		t.Errorf("%+v", st)
	}
}
