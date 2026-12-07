package contract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/forgia-labs/forgia/internal/vault"
)

type fileState int

const (
	fileAbsent fileState = iota
	filePresent
	fileTooLarge
)

// readOpt reads rel with the read policy. A missing file is fileAbsent and an
// oversized one fileTooLarge; policy, I/O and platform failures are errors.
func readOpt(ctx context.Context, s *vault.Store, rel string, max int64) (vault.Document, fileState, error) {
	doc, err := s.ReadFile(ctx, rel, max)
	if err == nil {
		return doc, filePresent, nil
	}
	if vault.IsNotFound(err) {
		return vault.Document{}, fileAbsent, nil
	}
	var ve *vault.Error
	if errors.As(err, &ve) && ve.Code == vault.CodeInvalidInput && ve.Err == nil {
		return vault.Document{}, fileTooLarge, nil
	}
	return vault.Document{}, fileAbsent, err
}

// Load reads the pair of ref. It never writes. It returns an error only for
// policy, I/O or platform failures (and invalid identifiers); every content
// finding is an Issue of the returned Pair: pair_missing, pair_pending,
// json_invalid, unsupported_format, schema, string_too_long, document_too_large,
// pair_identity, duplicate_id, dependency_invalid, guideline_path,
// marker_injection, pair_unbound, pair_block_* and the warning
// json_not_canonical. The Markdown and JSON are kept as exact bytes (a BOM or
// CRLF is not normalized; the digest is over exact bytes). FD or SDD is set
// only when the JSON parsed and satisfies the schema.
func Load(ctx context.Context, s *vault.Store, v *Validator, ref Ref) (*Pair, error) {
	if err := ref.Validate(); err != nil {
		return nil, err
	}
	paths := ref.Paths()
	p := &Pair{Ref: ref, Paths: paths}
	jdoc, jst, err := readOpt(ctx, s, paths.JSON, MaxContractBytes)
	if err != nil {
		return nil, err
	}
	mdoc, mst, err := readOpt(ctx, s, paths.Markdown, MaxMarkdownBytes)
	if err != nil {
		return nil, err
	}
	if err := s.CheckRead(paths.Pending); err != nil {
		return nil, err
	}
	pending, err := s.Exists(paths.Pending)
	if err != nil {
		return nil, err
	}
	p.Pending = pending
	if jst == filePresent {
		p.JSON, p.ContractRevision = jdoc.Data, jdoc.Revision
	}
	if mst == filePresent {
		p.Markdown, p.MarkdownRevision = mdoc.Data, mdoc.Revision
	}
	p.jsonTooLarge, p.markdownTooLarge = jst == fileTooLarge, mst == fileTooLarge
	var issues []Issue
	if p.jsonTooLarge {
		issues = append(issues, Issue{Rule: "document_too_large", Severity: SeverityError, Path: paths.JSON,
			Message: fmt.Sprintf("the JSON file exceeds the %d byte limit", MaxContractBytes)})
	}
	if p.markdownTooLarge {
		issues = append(issues, Issue{Rule: "document_too_large", Severity: SeverityError, Path: paths.Markdown,
			Message: fmt.Sprintf("the Markdown file exceeds the %d byte limit", MaxMarkdownBytes)})
	}
	if p.JSON != nil {
		vi := v.Validate(ref.Schema(), p.JSON)
		for i := range vi {
			vi[i].Path = paths.JSON
		}
		issues = append(issues, vi...)
		if !HasErrors(vi) {
			tree, err := ParseStrict(p.JSON)
			if err != nil {
				return nil, vault.Errorf(vault.CodeIO, "contract JSON parsed by the validator but not by the loader")
			}
			if ref.Kind == vault.DocSDD {
				var d SDD
				if err := json.Unmarshal(p.JSON, &d); err != nil {
					return nil, vault.Errorf(vault.CodeIO, "contract JSON does not decode into its type")
				}
				p.SDD = &d
				issues = append(issues, semantic{ref: ref, path: paths.JSON, checkRead: s.CheckRead}.check(tree, nil, p.SDD)...)
			} else {
				var d FD
				if err := json.Unmarshal(p.JSON, &d); err != nil {
					return nil, vault.Errorf(vault.CodeIO, "contract JSON does not decode into its type")
				}
				p.FD = &d
				issues = append(issues, semantic{ref: ref, path: paths.JSON, checkRead: s.CheckRead}.check(tree, p.FD, nil)...)
			}
		}
	}
	issues = append(issues, CheckPair(p.Markdown, p.JSON, p)...)
	p.Issues = issues
	return p, nil
}

// LoadLifecycle reads and validates lifecycle.json of ref. Absence is lc == nil
// and rev == "" with no error. The returned issues cover json_invalid,
// unsupported_format, schema, string_too_long, document_too_large and
// pair_identity (kind, fd or sdd differ from ref); lc is set only when the
// document satisfies the schema and names ref. Read-only.
func LoadLifecycle(ctx context.Context, s *vault.Store, v *Validator, ref Ref) (lc *Lifecycle, rev string, issues []Issue, err error) {
	if err := ref.Validate(); err != nil {
		return nil, "", nil, err
	}
	rel := ref.Paths().Lifecycle
	doc, st, err := readOpt(ctx, s, rel, MaxContractBytes)
	if err != nil {
		return nil, "", nil, err
	}
	switch st {
	case fileAbsent:
		return nil, "", nil, nil
	case fileTooLarge:
		return nil, "", []Issue{{Rule: "document_too_large", Severity: SeverityError, Path: rel,
			Message: fmt.Sprintf("the lifecycle file exceeds the %d byte limit", MaxContractBytes)}}, nil
	}
	issues = v.Validate(SchemaLifecycle, doc.Data)
	for i := range issues {
		issues[i].Path = rel
	}
	if HasErrors(issues) {
		return nil, doc.Revision, issues, nil
	}
	var l Lifecycle
	if err := json.Unmarshal(doc.Data, &l); err != nil {
		return nil, "", nil, vault.Errorf(vault.CodeIO, "lifecycle JSON does not decode into its type")
	}
	wantKind := string(ref.Kind)
	if l.Kind != wantKind || l.FD != ref.FD || l.SDD != ref.SDD {
		issues = append(issues, Issue{Rule: "pair_identity", Severity: SeverityError, Path: rel,
			Message: "the lifecycle kind, fd or sdd differs from its folder", Repair: repairIdentity})
		return nil, doc.Revision, issues, nil
	}
	if c, err := Canonical(doc.Data); err == nil && string(c)+"\n" != string(doc.Data) {
		issues = append(issues, Issue{Rule: "json_not_canonical", Severity: SeverityWarning, Path: rel,
			Message: "the lifecycle JSON is valid but not in canonical form", Repair: repairNotCanonical})
	}
	return &l, doc.Revision, issues, nil
}

// SDDSlot is one SDD of a feature: planned by the FD, present on disk, or both.
type SDDSlot struct {
	ID              string
	Planned, OnDisk bool
}

// EnumerateSDDs is the single SDD enumeration rule: the sorted union of the
// FD's planned_sdds ids and the directories under .forgia/fd/<FD>/sdd/ whose
// names are valid SDD ids. Other entries (files, symlinks, invalid names) are
// unexpected_entry warnings. A missing sdd directory contributes nothing.
// Archived SDDs are resolved elsewhere. Read-only; policy and I/O failures are
// errors.
func EnumerateSDDs(ctx context.Context, s *vault.Store, fd *Pair) ([]SDDSlot, []Issue, error) {
	slots := map[string]*SDDSlot{}
	if fd.FD != nil {
		for _, p := range fd.FD.PlannedSDDs {
			slots[p.ID] = &SDDSlot{ID: p.ID, Planned: true}
		}
	}
	dir := fd.Paths.Dir + "/sdd"
	var issues []Issue
	ents, err := s.ReadDir(ctx, dir)
	switch {
	case err == nil:
	case vault.IsNotFound(err):
		ents = nil
	default:
		return nil, nil, err
	}
	for _, e := range ents {
		if e.Kind == vault.KindDir && vault.ValidateID(vault.DocSDD, e.Name) == nil {
			if sl, ok := slots[e.Name]; ok {
				sl.OnDisk = true
			} else {
				slots[e.Name] = &SDDSlot{ID: e.Name, OnDisk: true}
			}
			continue
		}
		issues = append(issues, Issue{Rule: "unexpected_entry", Severity: SeverityWarning, Path: dir + "/" + e.Name,
			Message: "entry is not an SDD directory", Repair: "remove the entry or move it out of the sdd folder"})
	}
	out := make([]SDDSlot, 0, len(slots))
	for _, sl := range slots {
		out = append(out, *sl)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, issues, nil
}
