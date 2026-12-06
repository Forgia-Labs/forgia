package contract

import (
	"context"
	"sort"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Effective (derived) statuses, in addition to the stored ones of types.go.
const (
	StatusInProgress = "in-progress"
	StatusAccepted   = "accepted"
	StatusFinalized  = "finalized"
	StatusComplete   = "complete"
	// FlagApprovalStale marks a stored approval (FD approved, SDD ready) whose
	// bound revision is no longer the current one.
	FlagApprovalStale = "approval_stale"
)

// SDDState is the state of one SDD slot of a feature. Stored is the stored
// lifecycle status of an on-disk SDD (empty otherwise); Status is the effective
// status; ArchivedTerminal and ItemRevision describe the catalog item of an
// SDD that is not on disk.
type SDDState struct {
	ID               string
	Planned, OnDisk  bool
	Stored           string
	Status           Status
	ArchivedTerminal string
	ItemRevision     string
}

func storedStatus(lc *Lifecycle) string {
	if lc == nil {
		return StatusPlanned
	}
	return lc.Status
}

func bound(lc *Lifecycle, currentRev string) bool {
	return lc != nil && lc.ContractRevision != "" && lc.ContractRevision == currentRev
}

// EffectiveSDD computes the effective status of an SDD. lc nil (no lifecycle
// file) reads as stored planned; currentRev is the store revision of the
// contract JSON. First match wins: Finalized (or an archived item with
// terminal finalized) is finalized; stored cancelled (or an archived terminal
// cancelled) is cancelled; AcceptedFor the current revision is accepted;
// AttemptsPresent is in-progress; stored ready bound to currentRev is ready;
// otherwise planned. The flag approval_stale is set when the stored status is
// ready, not bound, and the value is planned or in-progress. A contract change
// after acceptance therefore returns in-progress. A Derived error is returned
// (fail closed); d nil means StoredOnly.
func EffectiveSDD(lc *Lifecycle, currentRev, fd, sdd string, d Derived) (Status, error) {
	if d == nil {
		d = StoredOnly{}
	}
	fin, err := d.Finalized(fd, sdd)
	if err != nil {
		return Status{}, err
	}
	if fin {
		return Status{Value: StatusFinalized}, nil
	}
	_, term, ok, err := d.Archived(sddIdentity(fd, sdd))
	if err != nil {
		return Status{}, err
	}
	if ok && term == StatusFinalized {
		return Status{Value: StatusFinalized}, nil
	}
	stored := storedStatus(lc)
	if stored == StatusCancelled || (ok && term == StatusCancelled) {
		return Status{Value: StatusCancelled}, nil
	}
	acc, err := d.AcceptedFor(fd, sdd, currentRev)
	if err != nil {
		return Status{}, err
	}
	if acc {
		return Status{Value: StatusAccepted}, nil
	}
	att, err := d.AttemptsPresent(fd, sdd)
	if err != nil {
		return Status{}, err
	}
	stale := stored == StatusReady && !bound(lc, currentRev)
	value := StatusPlanned
	switch {
	case att:
		value = StatusInProgress
	case stored == StatusReady && !stale:
		value = StatusReady
	}
	st := Status{Value: value}
	if stale && (value == StatusPlanned || value == StatusInProgress) {
		st.Flags = []string{FlagApprovalStale}
	}
	return st, nil
}

// EffectiveFD computes the effective status of an FD from its lifecycle, the
// current JSON revision and the states of its SDDs. An archived fd: item gives
// its terminal; stored rejected, abandoned and closed stand; stored planned
// (or no lifecycle) is planned; stored approved not bound to currentRev is
// planned with approval_stale (even when attempts exist); stored approved bound
// is complete when at least one SDD state exists, every state is finalized or
// cancelled and at least one is finalized (an all-cancelled FD is not complete;
// use abandoned); otherwise in-progress when any state is in-progress,
// accepted or finalized; otherwise approved. A Derived error is returned.
func EffectiveFD(lc *Lifecycle, currentRev, fd string, states []SDDState, d Derived) (Status, error) {
	if d == nil {
		d = StoredOnly{}
	}
	_, term, ok, err := d.Archived(fdIdentity(fd))
	if err != nil {
		return Status{}, err
	}
	if ok && term != "" {
		return Status{Value: term}, nil
	}
	switch stored := storedStatus(lc); stored {
	case StatusRejected, StatusAbandoned, StatusClosed:
		return Status{Value: stored}, nil
	case StatusApproved:
		if !bound(lc, currentRev) {
			return Status{Value: StatusPlanned, Flags: []string{FlagApprovalStale}}, nil
		}
	default:
		return Status{Value: StatusPlanned}, nil
	}
	finalized, allDone, active := 0, len(states) > 0, false
	for _, s := range states {
		switch s.Status.Value {
		case StatusFinalized:
			finalized++
			active = true
		case StatusCancelled:
		default:
			allDone = false
			if s.Status.Value == StatusInProgress || s.Status.Value == StatusAccepted {
				active = true
			}
		}
	}
	switch {
	case allDone && finalized > 0:
		return Status{Value: StatusComplete}, nil
	case active:
		return Status{Value: StatusInProgress}, nil
	}
	return Status{Value: StatusApproved}, nil
}

// CollectSDDStates enumerates the SDDs of a feature with EnumerateSDDs (the
// union of planned_sdds and the on-disk folders) and computes each state. An
// on-disk SDD is loaded (Load, LoadLifecycle) and gets EffectiveSDD; an
// unloadable pair is planned unless Derived.Finalized says otherwise. A slot
// absent from disk is resolved with Archived("sdd:FD/SDD"): terminal finalized
// is finalized, cancelled is cancelled, anything else or not found is planned
// (missing). An SDD archived while its FD is active therefore counts as
// finalized. fdPair is the loaded parent. Read-only.
func CollectSDDStates(ctx context.Context, s *vault.Store, env Env, fdPair *Pair) ([]SDDState, error) {
	if err := env.validate(); err != nil {
		return nil, err
	}
	d := env.derived()
	slots, _, err := EnumerateSDDs(ctx, s, fdPair)
	if err != nil {
		return nil, err
	}
	fd := fdPair.Ref.FD
	out := make([]SDDState, 0, len(slots))
	for _, sl := range slots {
		st := SDDState{ID: sl.ID, Planned: sl.Planned, OnDisk: sl.OnDisk}
		ref := Ref{Kind: vault.DocSDD, FD: fd, SDD: sl.ID}
		if sl.OnDisk {
			p, err := Load(ctx, s, env.Validator, ref)
			if err != nil {
				return nil, err
			}
			lc, _, _, err := LoadLifecycle(ctx, s, env.Validator, ref)
			if err != nil {
				return nil, err
			}
			if p.SDD == nil {
				fin, err := d.Finalized(fd, sl.ID)
				if err != nil {
					return nil, err
				}
				st.Status = Status{Value: StatusPlanned}
				if fin {
					st.Status = Status{Value: StatusFinalized}
				}
			} else {
				if lc != nil {
					st.Stored = lc.Status
				}
				if st.Status, err = EffectiveSDD(lc, p.ContractRevision, fd, sl.ID, d); err != nil {
					return nil, err
				}
			}
		} else {
			rev, term, ok, err := d.Archived(sddIdentity(fd, sl.ID))
			if err != nil {
				return nil, err
			}
			st.Status = Status{Value: StatusPlanned}
			if ok {
				st.ArchivedTerminal, st.ItemRevision = term, rev
				switch term {
				case StatusFinalized, StatusCancelled:
					st.Status = Status{Value: term}
				}
			}
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
