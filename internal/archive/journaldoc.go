package archive

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Journal is the in-memory form of a journal document (005B writes it, this
// package parses it for Verify).
type Journal struct {
	Txn, Kind, State, CreatedAt, UpdatedAt string
	Prune                                  bool
	Items                                  []JournalItem
	Packs                                  []JournalPack
	Sources                                []JournalSource
	Transitions                            []JournalTransition
	Notes                                  []string
	AbortReason                            string
}

// JournalItem is one item of a pack transaction.
type JournalItem struct {
	Identity, ItemRevision                               string
	Sequence                                             int
	Terminal, ContractRevision, ArchivedAt, Action, Pack string
}

// JournalPack is one pack of a transaction; PackSHA256 and Size are zero
// before state built.
type JournalPack struct {
	Name          string
	Items         []string
	Members       int
	MembersDigest string
	PackSHA256    string
	Size          int64
}

// JournalSource is one source pack of a repack.
type JournalSource struct {
	Pack, PackSHA256 string
	Size             int64
	IndexSHA256      string
}

// JournalTransition is one entry of the state history.
type JournalTransition struct{ State, At string }

type journalItemJSON struct {
	Identity         string `json:"identity"`
	ItemRevision     string `json:"item_revision"`
	Sequence         int    `json:"sequence"`
	Terminal         string `json:"terminal"`
	ContractRevision string `json:"contract_revision,omitempty"`
	ArchivedAt       string `json:"archived_at"`
	Action           string `json:"action"`
	Pack             string `json:"pack"`
}

type journalPackJSON struct {
	Name          string   `json:"name"`
	Items         []string `json:"items"`
	Members       int      `json:"members"`
	MembersDigest string   `json:"members_digest"`
	PackSHA256    string   `json:"pack_sha256,omitempty"`
	Size          int64    `json:"size,omitempty"`
}

type journalSourceJSON struct {
	Pack        string `json:"pack"`
	PackSHA256  string `json:"pack_sha256"`
	Size        int64  `json:"size"`
	IndexSHA256 string `json:"index_sha256"`
}

type journalTransitionJSON struct {
	State string `json:"state"`
	At    string `json:"at"`
}

type journalJSON struct {
	Schema      string                  `json:"schema"`
	Txn         string                  `json:"txn"`
	Kind        string                  `json:"kind"`
	State       string                  `json:"state"`
	CreatedAt   string                  `json:"created_at"`
	UpdatedAt   string                  `json:"updated_at"`
	Prune       bool                    `json:"prune"`
	Items       []journalItemJSON       `json:"items"`
	Packs       []journalPackJSON       `json:"packs"`
	Sources     []journalSourceJSON     `json:"sources"`
	Transitions []journalTransitionJSON `json:"transitions"`
	Notes       []string                `json:"notes"`
	AbortReason string                  `json:"abort_reason,omitempty"`
}

// JournalRel returns the project-relative path of a journal.
func JournalRel(txn string) string { return journalDir + "/" + txn + ".json" }

var (
	journalStates = map[string]bool{"planned": true, "built": true, "published": true, "committed": true, "retiring": true, "done": true, "aborted": true}
	terminals     = map[string]bool{"finalized": true, "cancelled": true, "closed": true, "rejected": true, "abandoned": true}
	actions       = map[string]bool{"new": true, "restore": true, "catalogued": true}
)

func jrule(rule, format string, args ...any) error {
	return errf(vault.CodeConflict, rule, format, args...)
}

// validateJournal applies the field forms and the read-side Go rules
// (journal_kind, journal_state_end and friends). The transition table is the
// transaction code's, not checked here.
func validateJournal(j *Journal) error {
	if !ValidTxn(j.Txn) {
		return jrule("journal_txn", "the journal txn is invalid")
	}
	if j.Kind != "pack" && j.Kind != "repack" {
		return jrule("journal_kind", "the journal kind is %q", j.Kind)
	}
	if !journalStates[j.State] {
		return jrule("journal_state", "the journal state is %q", j.State)
	}
	if !validTime(j.CreatedAt) || !validTime(j.UpdatedAt) {
		return jrule("journal_time", "the journal times are not canonical UTC times")
	}
	if len(j.Items) > MaxTxnItems || len(j.Packs) > MaxMembers || len(j.Sources) > MaxMembers {
		return jrule("journal_size", "the journal lists too many items, packs or sources")
	}
	switch j.Kind {
	case "pack":
		if len(j.Sources) != 0 {
			return jrule("journal_kind", "a pack journal has no sources")
		}
	case "repack":
		if len(j.Items) != 0 || j.Prune || len(j.Sources) == 0 {
			return jrule("journal_kind", "a repack journal has sources and no items and no prune")
		}
	}
	for i, it := range j.Items {
		id, err := ParseIdentity(it.Identity)
		if err != nil || id.Revision != "" {
			return jrule("journal_item", "item %d has an invalid identity", i)
		}
		if !validRev(it.ItemRevision) || it.Sequence < 1 || it.Sequence > 1<<31-1 || !terminals[it.Terminal] ||
			(it.ContractRevision != "" && !validRev(it.ContractRevision)) || !validTime(it.ArchivedAt) || !actions[it.Action] ||
			(it.Pack != "" && !ValidPackName(it.Pack)) {
			return jrule("journal_item", "item %d has an invalid field", i)
		}
	}
	for i, p := range j.Packs {
		if !ValidPackName(p.Name) || len(p.Items) < 1 || len(p.Items) > MaxTxnItems || p.Members < 1 || p.Members > MaxMembers ||
			!validRev(p.MembersDigest) || (p.PackSHA256 != "" && !validRev(p.PackSHA256)) || p.Size < 0 {
			return jrule("journal_pack", "pack %d has an invalid field", i)
		}
		for _, r := range p.Items {
			if !validRev(r) {
				return jrule("journal_pack", "pack %d lists an invalid item revision", i)
			}
		}
	}
	for i, sr := range j.Sources {
		if !ValidPackName(sr.Pack) || !validRev(sr.PackSHA256) || sr.Size < 1 || !validRev(sr.IndexSHA256) {
			return jrule("journal_source", "source %d has an invalid field", i)
		}
	}
	if n := len(j.Transitions); n < 1 || n > 12 {
		return jrule("journal_state_end", "the journal has %d transitions, expected 1 to 12", n)
	}
	for i, t := range j.Transitions {
		if !journalStates[t.State] || !validTime(t.At) {
			return jrule("journal_state_end", "transition %d is invalid", i)
		}
	}
	if j.Transitions[len(j.Transitions)-1].State != j.State {
		return jrule("journal_state_end", "the last transition does not name the state %s", j.State)
	}
	if len(j.Notes) > 500 {
		return jrule("journal_notes", "the journal has more than 500 notes")
	}
	for _, n := range j.Notes {
		if len(n) > 512 {
			return jrule("journal_notes", "a journal note exceeds 512 bytes")
		}
	}
	if j.AbortReason != "" && (j.State != "aborted" || len(j.AbortReason) > 512) {
		return jrule("journal_abort_reason", "abort_reason is only valid with state aborted and at most 512 bytes")
	}
	return nil
}

func toJSON(j Journal) journalJSON {
	d := journalJSON{Schema: SchemaJournal, Txn: j.Txn, Kind: j.Kind, State: j.State, CreatedAt: j.CreatedAt,
		UpdatedAt: j.UpdatedAt, Prune: j.Prune, AbortReason: j.AbortReason,
		Items: []journalItemJSON{}, Packs: []journalPackJSON{}, Sources: []journalSourceJSON{},
		Transitions: []journalTransitionJSON{}, Notes: []string{}}
	for _, it := range j.Items {
		d.Items = append(d.Items, journalItemJSON(it))
	}
	for _, p := range j.Packs {
		d.Packs = append(d.Packs, journalPackJSON{Name: p.Name, Items: append([]string{}, p.Items...), Members: p.Members,
			MembersDigest: p.MembersDigest, PackSHA256: p.PackSHA256, Size: p.Size})
	}
	for _, sr := range j.Sources {
		d.Sources = append(d.Sources, journalSourceJSON(sr))
	}
	for _, t := range j.Transitions {
		d.Transitions = append(d.Transitions, journalTransitionJSON(t))
	}
	d.Notes = append(d.Notes, j.Notes...)
	return d
}

// MarshalJournal returns the canonical journal plus a newline. It applies the
// field forms and Go rules (the schema is applied by ParseJournal) and checks
// the size against the stored document limit.
func MarshalJournal(j Journal) ([]byte, error) {
	if err := validateJournal(&j); err != nil {
		return nil, err
	}
	c, err := contract.CanonicalOf(toJSON(j))
	if err != nil {
		return nil, invalid("the journal cannot be encoded")
	}
	c = append(c, '\n')
	if len(c) > maxStoredDoc {
		return nil, errf(vault.CodeInvalidInput, "document_too_large", "the journal exceeds the %d byte limit", maxStoredDoc)
	}
	return c, nil
}

// ParseJournal validates b (schema, then Go rules); txn is the file stem.
func ParseJournal(sc *Schemas, txn string, b []byte) (*Journal, error) {
	if err := sc.check(SchemaJournal, JournalRel(txn), b, "schema"); err != nil {
		return nil, err
	}
	var d journalJSON
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, errCause(vault.CodeConflict, "json_invalid", err, "the journal does not decode")
	}
	if d.Txn != txn {
		return nil, jrule("journal_txn", "the journal names transaction %s but the file is %s", d.Txn, txn)
	}
	j := &Journal{Txn: d.Txn, Kind: d.Kind, State: d.State, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
		Prune: d.Prune, Notes: d.Notes, AbortReason: d.AbortReason}
	for _, it := range d.Items {
		j.Items = append(j.Items, JournalItem(it))
	}
	for _, p := range d.Packs {
		j.Packs = append(j.Packs, JournalPack{Name: p.Name, Items: p.Items, Members: p.Members, MembersDigest: p.MembersDigest,
			PackSHA256: p.PackSHA256, Size: p.Size})
	}
	for _, sr := range d.Sources {
		j.Sources = append(j.Sources, JournalSource(sr))
	}
	for _, t := range d.Transitions {
		j.Transitions = append(j.Transitions, JournalTransition(t))
	}
	if err := validateJournal(j); err != nil {
		return nil, err
	}
	return j, nil
}

// JournalFile is one journal read from disk; Journal is nil when Issues has
// an error; Revision is the store revision of the bytes read.
type JournalFile struct {
	Txn, Rel string
	Journal  *Journal
	Revision string
	Issues   []contract.Issue
}

// ListJournals reads every journal under journal/, sorted by txn; a corrupt
// one carries its issue. Policy and I/O failures are errors. It takes no lock.
func ListJournals(ctx context.Context, s *vault.Store, k Kit) ([]JournalFile, error) {
	entries, err := s.ReadDir(ctx, journalDir)
	if err != nil {
		if vault.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []JournalFile
	for _, e := range entries {
		stem := strings.TrimSuffix(e.Name, ".json")
		if stem == e.Name || e.Kind != vault.KindFile || !ValidTxn(stem) {
			continue
		}
		rel := JournalRel(stem)
		doc, err := s.ReadFile(ctx, rel, maxStoredDoc)
		jf := JournalFile{Txn: stem, Rel: rel}
		if err != nil {
			var ve *vault.Error
			if errors.As(err, &ve) && ve.Code == vault.CodeInvalidInput && ve.Err == nil {
				jf.Issues = []contract.Issue{issue("document_too_large", rel, "the journal exceeds the document limit", "")}
				out = append(out, jf)
				continue
			}
			return nil, err
		}
		jf.Revision = doc.Revision
		j, perr := ParseJournal(k.Schemas, stem, doc.Data)
		if perr != nil {
			jf.Issues = issuesOf(perr, rel)
		} else {
			jf.Journal = j
		}
		out = append(out, jf)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Txn < out[j].Txn })
	return out, nil
}

// issuesOf turns an error of this package into issues for a path.
func issuesOf(err error, rel string) []contract.Issue {
	var e *Error
	if errors.As(err, &e) {
		if len(e.Issues) > 0 {
			return e.Issues
		}
		rule := e.Rule
		if rule == "" {
			rule = "invalid"
		}
		return []contract.Issue{issue(rule, rel, e.V.Message, "")}
	}
	return []contract.Issue{issue("invalid", rel, err.Error(), "")}
}
