package archive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// ItemResult is one item of a pack transaction as reported to the caller.
type ItemResult struct {
	Identity, ItemRevision string
	Sequence               int
	Terminal, Action, Pack string
	Pruned                 bool
}

// SkippedItem is an active item that was not packed under All, with its blockers.
type SkippedItem struct {
	Identity string
	Blockers []contract.Issue
}

type planItem struct {
	id   Identity
	cand *Candidate
	ji   JournalItem
}

type planPack struct {
	jp   JournalPack
	rels map[string]string // member name -> active source path
	refs []MemberRef
}

type txnPlan struct {
	items   []*planItem
	packs   []*planPack
	skipped []SkippedItem
}

type limitsDoc struct {
	MaxMembers     int   `json:"max_members"`
	MaxItemFiles   int   `json:"max_item_files"`
	MaxTxnItems    int   `json:"max_txn_items"`
	MaxRatio       int   `json:"max_ratio"`
	MaxMemberBytes int64 `json:"max_member_bytes"`
	MaxTotalBytes  int64 `json:"max_total_bytes"`
}

func limitsOf(l Limits) limitsDoc {
	return limitsDoc{l.MaxMembers, l.MaxItemFiles, l.MaxTxnItems, l.MaxRatio, l.MaxMemberBytes, l.MaxTotalBytes}
}

func hex8Of(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:8]
}

// txnName derives the transaction id from the canonical plan input (no txn,
// no pack name, no sequence) and appends -2, -3 ... while a journal of that
// name exists (decision 18).
func txnName(s *vault.Store, now time.Time, input any) (string, error) {
	c, err := contract.CanonicalOf(input)
	if err != nil {
		return "", invalid("the plan input cannot be encoded")
	}
	sum := sha256.Sum256(c)
	base := "tx-" + compactStamp(now) + "-" + hex.EncodeToString(sum[:])[:8]
	name := base
	for n := 2; ; n++ {
		ok, err := s.Exists(JournalRel(name))
		if err != nil {
			return "", err
		}
		if !ok {
			return name, nil
		}
		if n > 999 {
			return "", invalid("too many transactions with the same plan")
		}
		name = base + "-" + strconv.Itoa(n)
	}
}

// usedPackNames lists the pack names present in packs/, retired/ and quarantine/.
func usedPackNames(ctx context.Context, s *vault.Store) (map[string]bool, error) {
	used := map[string]bool{}
	add := func(name string) {
		for _, suf := range []string{".index.json", ".zip"} {
			if stem, ok := strings.CutSuffix(name, suf); ok && ValidPackName(stem) {
				used[stem] = true
			}
		}
	}
	ents, err := s.ReadDir(ctx, packsDir)
	if err != nil && !vault.IsNotFound(err) {
		return nil, err
	}
	for _, e := range ents {
		add(e.Name)
	}
	for _, top := range []string{retiredDir, quarantine} {
		dirs, err := s.ReadDir(ctx, top)
		if err != nil {
			if vault.IsNotFound(err) {
				continue
			}
			return nil, err
		}
		for _, d := range dirs {
			if d.Kind != vault.KindDir {
				continue
			}
			sub, err := s.ReadDir(ctx, top+"/"+d.Name)
			if err != nil {
				if vault.IsNotFound(err) {
					continue
				}
				return nil, err
			}
			for _, e := range sub {
				add(e.Name)
			}
		}
	}
	return used, nil
}

// packNames derives the name of every pack from the txn, its ordinal and its
// members digest, with a salt when the name exists (decision 18).
func packNames(ctx context.Context, s *vault.Store, txn string, now time.Time, digests []string) ([]string, error) {
	used, err := usedPackNames(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(digests))
	day := now.UTC().Format("20060102")
	for i, d := range digests {
		for salt := 0; ; salt++ {
			seed := txn + "|" + strconv.Itoa(i) + "|" + d
			if salt > 0 {
				seed += "|" + strconv.Itoa(salt)
			}
			name := "pack-" + day + "-" + hex8Of(seed)
			if !used[name] {
				used[name] = true
				out[i] = name
				break
			}
		}
	}
	return out, nil
}

// parseRequestIDs validates the identities of a pack request.
func parseRequestIDs(in []string) ([]Identity, error) {
	seen := map[string]bool{}
	var out []Identity
	for _, s := range in {
		id, err := ParseIdentity(s)
		if err != nil {
			return nil, err
		}
		if id.Revision != "" {
			return nil, invalid("a pack request names identities without @revision")
		}
		if !seen[id.Base()] {
			seen[id.Base()] = true
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Base() < out[j].Base() })
	return out, nil
}

// selectCandidates is plan phase (a), run under the vault lock: collect the
// selection (decision 2). Explicit identities with any blocker are refused
// as a whole; under All the unpackable items are returned as skipped.
func selectCandidates(ctx context.Context, tx *vault.Tx, s *vault.Store, k Kit, ids []Identity, all bool) ([]*Candidate, []SkippedItem, error) {
	cctx := withLegacyCache(ctx, s)
	if all {
		var err error
		if ids, err = Discover(cctx, s, k); err != nil {
			return nil, nil, err
		}
	}
	sel := NewSelection(ids...)
	var cands []*Candidate
	var skipped []SkippedItem
	type refusal struct {
		base    string
		blocker []contract.Issue
	}
	var refused []refusal
	handle := func(c *Candidate) {
		switch {
		case len(c.Blockers) == 0:
			cands = append(cands, c)
		case all:
			skipped = append(skipped, SkippedItem{Identity: c.Identity.Base(), Blockers: c.Blockers})
			sel = sel.Without(c.Identity.Base())
		default:
			refused = append(refused, refusal{c.Identity.Base(), c.Blockers})
		}
	}
	// SDDs and legacy FDs first; under All a skipped one leaves the selection
	// before the FDs are collected, so it never satisfies its FD's slot.
	for _, pass := range []bool{false, true} {
		for _, id := range ids {
			if (id.Kind == KindFD) != pass {
				continue
			}
			c, err := Collect(cctx, tx, s, k, id, sel)
			if err != nil {
				return nil, nil, err
			}
			handle(c)
		}
	}
	if len(refused) > 0 {
		// Groups by identity, in identity order across kinds (fd:, legacy-fd:, sdd:).
		sort.SliceStable(refused, func(i, j int) bool { return refused[i].base < refused[j].base })
		var details []contract.Issue
		for _, g := range refused {
			details = append(details, g.blocker...)
		}
		return nil, nil, &contract.PreconditionError{Details: details}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].Identity.Base() < cands[j].Identity.Base() })
	sort.Slice(skipped, func(i, j int) bool { return skipped[i].Identity < skipped[j].Identity })
	return cands, skipped, nil
}

// planActions is plan phase (b), under the archive lock only: the action,
// sequence and archive time of every candidate (decisions 4 and 7).
func planActions(ctx context.Context, s *vault.Store, k Kit, now time.Time, cands []*Candidate) ([]*planItem, error) {
	rs := NewResolver(s, k)
	var out []*planItem
	for _, c := range cands {
		rev, err := ManifestOf(c).Revision()
		if err != nil {
			return nil, err
		}
		existing, err := ReadCatalog(ctx, s, k, c.Identity)
		if err != nil {
			return nil, err
		}
		pi := &planItem{id: c.Identity, cand: c}
		pi.ji = JournalItem{Identity: c.Identity.Base(), ItemRevision: rev, Terminal: c.Terminal,
			ContractRevision: c.ContractRevision, ArchivedAt: utcStamp(now), Action: "new"}
		maxSeq := 0
		var found *CatalogItem
		for i := range existing {
			if existing[i].Sequence > maxSeq {
				maxSeq = existing[i].Sequence
			}
			if existing[i].ItemRevision == rev {
				found = &existing[i]
			}
		}
		switch {
		case found == nil:
			pi.ji.Sequence = maxSeq + 1
		default:
			pi.ji.Sequence, pi.ji.Terminal, pi.ji.ContractRevision, pi.ji.ArchivedAt = found.Sequence, found.Terminal, found.ContractRevision, found.ArchivedAt
			_, lerr := rs.Locate(ctx, &Item{CatalogItem: *found, Rel: ItemRel(c.Identity, rev)})
			switch {
			case lerr == nil:
				pi.ji.Action = "catalogued"
			case ruleIs2(lerr, "item_unresolved"):
				pi.ji.Action = "restore"
			default:
				return nil, lerr
			}
		}
		out = append(out, pi)
	}
	return out, nil
}

func ruleIs2(err error, rule string) bool {
	r, ok := RuleOf(err)
	return ok && r == rule
}

// binPack groups the new and restore items into packs (decision 11): items are
// never split; a new pack starts when the next item would exceed a limit.
func binPack(items []*planItem, lim Limits) ([]*planPack, error) {
	var packs []*planPack
	var cur *planPack
	var curBytes int64
	for _, it := range items {
		if it.ji.Action == "catalogued" {
			continue
		}
		var size int64
		for _, f := range it.cand.Files {
			size += f.Size
		}
		n := len(it.cand.Files)
		if n > lim.MaxMembers || size > lim.MaxTotalBytes {
			return nil, errf(vault.CodeInvalidInput, ruleItemTooLarge, "%s does not fit one pack under the limits", it.ji.Identity)
		}
		if cur != nil && (len(cur.refs)+n > lim.MaxMembers || curBytes+size > lim.MaxTotalBytes) {
			cur = nil
		}
		if cur == nil {
			cur = &planPack{rels: map[string]string{}}
			packs = append(packs, cur)
			curBytes = 0
		}
		cur.jp.Items = append(cur.jp.Items, it.ji.ItemRevision)
		for _, f := range it.cand.Files {
			m := memberName(it.ji.ItemRevision, f.LogicalPath)
			cur.refs = append(cur.refs, MemberRef{Member: m, LogicalPath: f.LogicalPath, SHA256: f.SHA256, Size: f.Size})
			cur.rels[m] = f.Rel
		}
		curBytes += size
	}
	for _, p := range packs {
		d, err := MembersDigest(p.refs)
		if err != nil {
			return nil, err
		}
		p.jp.Members, p.jp.MembersDigest = len(p.refs), d
	}
	return packs, nil
}

// assignPacks names the packs and records each item's pack.
func assignPacks(items []*planItem, packs []*planPack, names []string) {
	byRev := map[string]string{}
	for i, p := range packs {
		p.jp.Name = names[i]
		for _, rev := range p.jp.Items {
			byRev[rev] = p.jp.Name
		}
	}
	for _, it := range items {
		if it.ji.Action != "catalogued" {
			it.ji.Pack = byRev[it.ji.ItemRevision]
		}
	}
}

type planInputItem struct {
	Identity     string `json:"identity"`
	ItemRevision string `json:"item_revision"`
	Action       string `json:"action"`
}

type planInput struct {
	Kind   string          `json:"kind"`
	Prune  bool            `json:"prune"`
	Now    string          `json:"now"`
	Limits limitsDoc       `json:"limits"`
	Items  []planInputItem `json:"items"`
}
