package archive

import (
	"context"
	"strings"
	"time"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Transition table of section 2.
var journalTransitions = map[string]map[string]bool{
	"pack": {
		"planned>built": true, "planned>aborted": true, "built>published": true, "built>aborted": true,
		"published>committed": true, "published>aborted": true, "committed>done": true,
	},
	"repack": {
		"planned>built": true, "planned>aborted": true, "built>published": true, "built>aborted": true,
		"published>retiring": true, "published>aborted": true, "retiring>done": true,
	},
}

func transitionAllowed(kind, from, to string) bool { return journalTransitions[kind][from+">"+to] }

// utcStamp is the canonical UTC time form of the documents.
func utcStamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

// compactStamp is the compact UTC form used in names.
func compactStamp(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

const (
	modeRun     = "run"
	modeRecover = "recover"
)

// txnRun is the state of one transaction (a pack or repack run, or the
// recovery of one journal): the journal as last written and its store
// revision. It lives under the archive lock.
type txnRun struct {
	s    *vault.Store
	k    Kit
	lim  Limits
	now  time.Time
	mode string // modeRun or modeRecover (labels and step points)

	j    Journal
	jrev string

	verified map[string]*PackInfo // verified packs of this run, by name
	foreign  map[string]bool      // conflicting foreign files left in place
	warnings []contract.Issue
	notes    []string // prune findings, written with the done transition
	actions  []string // recovery actions, for the report
}

func newRun(s *vault.Store, k Kit, lim Limits, now time.Time, mode string) *txnRun {
	return &txnRun{s: s, k: k, lim: lim, now: now, mode: mode, verified: map[string]*PackInfo{}, foreign: map[string]bool{}}
}

// label names a withVault call site: "abort.move" in a run, "recover.move"
// in recovery, "publish.rename" becomes "recover.publish.rename".
func (r *txnRun) label(name string) string {
	if r.mode == modeRecover {
		return "recover." + strings.TrimPrefix(name, "abort.")
	}
	return name
}

// hook fires the step point "<kind>.<name>" in a run and recover.after_action
// in recovery (the hooks of the pack points are not reported twice).
func (r *txnRun) hook(name string) error {
	if r.mode == modeRecover {
		return r.k.step("recover.after_action")
	}
	return r.k.step(r.j.Kind + "." + name)
}

func cloneJournal(j Journal) Journal {
	c := j
	c.Items = append([]JournalItem(nil), j.Items...)
	c.Packs = make([]JournalPack, len(j.Packs))
	for i, p := range j.Packs {
		p.Items = append([]string(nil), p.Items...)
		c.Packs[i] = p
	}
	c.Sources = append([]JournalSource(nil), j.Sources...)
	c.Transitions = append([]JournalTransition(nil), j.Transitions...)
	c.Notes = append([]string(nil), j.Notes...)
	return c
}

// newJournal returns the planned journal of a transaction.
func newJournal(kind, txn string, now time.Time, prune bool) Journal {
	at := utcStamp(now)
	return Journal{Txn: txn, Kind: kind, State: "planned", CreatedAt: at, UpdatedAt: at, Prune: prune,
		Transitions: []JournalTransition{{State: "planned", At: at}}}
}

// createJournal writes the planned journal (create-once) under its own short
// vault lock. The size and form are checked before the lock is taken.
func (r *txnRun) createJournal(ctx context.Context, label string) error {
	data, err := MarshalJournal(r.j)
	if err != nil {
		return err
	}
	return withVault(ctx, r.s, r.k, label, func(tx *vault.Tx) error {
		doc, err := tx.Create(ctx, JournalRel(r.j.Txn), data)
		if err != nil {
			return err
		}
		r.jrev = doc.Revision
		return nil
	})
}

// replaceIn moves the journal to state to inside an open vault closure: the
// transition must be in the table, mut edits a copy, updated_at and the
// transition history are set from Now, the replace is guarded by the store
// revision of the bytes written last (journal_conflict when it is stale).
func (r *txnRun) replaceIn(ctx context.Context, tx *vault.Tx, to string, mut func(*Journal)) error {
	if !transitionAllowed(r.j.Kind, r.j.State, to) {
		return errf(vault.CodeConflict, ruleJournalState, "the journal cannot move from %s to %s", r.j.State, to)
	}
	n := cloneJournal(r.j)
	if mut != nil {
		mut(&n)
	}
	n.State = to
	n.UpdatedAt = utcStamp(r.now)
	n.Transitions = append(n.Transitions, JournalTransition{State: to, At: n.UpdatedAt})
	data, err := MarshalJournal(n)
	if err != nil {
		return err
	}
	doc, err := tx.Replace(ctx, JournalRel(r.j.Txn), r.jrev, data)
	if err != nil {
		if vault.CodeOf(err) == vault.CodeConflict {
			return errCause(vault.CodeConflict, ruleJournalConflict, err, "the journal %s was changed by someone else", r.j.Txn)
		}
		return err
	}
	r.j, r.jrev = n, doc.Revision
	return nil
}

// transition is replaceIn under its own short vault lock.
func (r *txnRun) transition(ctx context.Context, label, to string, mut func(*Journal)) error {
	return withVault(ctx, r.s, r.k, label, func(tx *vault.Tx) error {
		return r.replaceIn(ctx, tx, to, mut)
	})
}

// addNote appends a bounded note (500 notes of 512 bytes at most).
func addNote(j *Journal, note string) {
	if len(j.Notes) >= 500 {
		return
	}
	j.Notes = append(j.Notes, trunc(note, 512))
}
