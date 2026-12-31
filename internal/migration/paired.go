package migration

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/records"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Paired families. A paired member must validate as it is, not stale, in the
// original vault (contract.ValidateFD and contract.ValidateSDD), and its
// records must verify (records.InventoryOf, the result that `forgia attempt
// list` prints). Both are the existing read-only functions. Then every
// reference that names a path under .forgia/ must hold in the new vault.

// neverImported are the top-level directories whose content is never
// imported.
var neverImported = map[string]string{
	devGuideDir: CategoryDevGuide, "logs": CategoryLogs, "run": CategoryRun, "ops": CategoryOps,
	"learnings": CategoryLearnings, "archive": CategoryArchive,
}

// pairedMembers builds the members of the paired folder of id: the FD, and
// one member for each directory sdd/<SDD-ID>. Every leaf of the folder
// belongs to exactly one of them.
func (b *builder) pairedMembers(id string) *family {
	dir := fdDir + "/" + id
	f := &family{id: id, layout: layoutPaired, dir: dir, contexts: map[string]bool{}}
	fd := &member{id: id, kind: "fd", form: formPairedFD, path: dir}
	f.members = append(f.members, fd)
	for _, e := range b.inv.children(dir + "/sdd") {
		if e.Kind == vault.KindDir && vault.ValidateID(vault.DocSDD, baseName(e.Path)) == nil {
			f.members = append(f.members, &member{id: id + "/" + baseName(e.Path), kind: "sdd", form: formPairedSDD, path: e.Path})
		}
	}
	for _, e := range b.inv.under(dir) {
		if !e.leaf() || e.Outside {
			continue
		}
		owner := fd
		for _, m := range f.members[1:] {
			if strings.HasPrefix(e.Path, m.path+"/") {
				owner = m
			}
		}
		owner.files = append(owner.files, e.Path)
	}
	return f
}

// pairedAmbiguous lists every member of a paired folder with one cause.
func (b *builder) pairedAmbiguous(id string, cause fault) error {
	f := b.pairedMembers(id)
	for _, m := range f.members {
		b.manualMember(m, cause)
	}
	b.cover(f.dir, dispManual)
	return nil
}

// judgePaired decides the paired family of id.
func (b *builder) judgePaired(id string) error {
	f := b.pairedMembers(id)
	fd := f.members[0]
	for _, m := range f.members {
		b.checkMemberFiles(m, true)
	}

	kit := b.opts.Kit
	if kit.Schemas == nil || kit.Env.Validator == nil {
		fd.fault(ReasonContractInvalid, "no contract validator is available, so the pair cannot be validated")
		b.settle(f)
		b.cover(f.dir, dispManual)
		return nil
	}
	env := kit.Env

	b.trace("validate", f.dir)
	rep, err := contract.ValidateFD(b.ctx, b.s, env, id)
	if err := b.validation(fd, rep, err); err != nil {
		return err
	}
	ref := contract.Ref{Kind: vault.DocFD, FD: id}
	if err := b.contractPins(f, fd, ref); err != nil {
		return err
	}
	for _, m := range f.members[1:] {
		sdd := baseName(m.path)
		b.trace("validate", m.path)
		rep, err := contract.ValidateSDD(b.ctx, b.s, env, id, sdd)
		if err := b.validation(m, rep, err); err != nil {
			return err
		}
		inv, err := records.InventoryOf(b.ctx, b.s, kit, id, sdd)
		switch {
		case err != nil:
			if !softFailure(err) {
				return err
			}
			m.fault(memberReason(err, ReasonRecordsUnverified), "the records cannot be verified: "+errorMessage(err))
		case !inv.Verified:
			m.fault(ReasonRecordsUnverified, "the records of "+m.id+" do not verify"+attemptIssues(inv))
		}
		// A root-level legacy SDD that names this FD and this SDD id makes the
		// family ambiguous, in the paired layout as in the legacy one.
		if root, ok := b.fams.rootClaims[id][sdd]; ok {
			m.fault(ReasonAmbiguousID, "the root-level file "+root+" declares the same FD and the same SDD id")
		}
		if err := b.contractPins(f, m, contract.Ref{Kind: vault.DocSDD, FD: id, SDD: sdd}); err != nil {
			return err
		}
		if err := b.attemptPins(f, m, protocolDocuments(inv, m.path, id, sdd)); err != nil {
			return err
		}
	}
	b.settle(f)
	// A file of the folder that no member lists keeps the family's outcome.
	b.cover(f.dir, dispManual)
	return nil
}

func memberReason(err error, fallback string) string {
	if vault.CodeOf(err) == vault.CodePolicyDenied {
		return ReasonPolicyDenied
	}
	return fallback
}

// attemptIssues names the rules of the findings of an inventory.
func attemptIssues(inv records.Inventory) string {
	seen := map[string]bool{}
	var rules []string
	for _, a := range inv.Attempts {
		for _, i := range a.Issues {
			if i.Severity == contract.SeverityError && !seen[i.Rule] {
				seen[i.Rule] = true
				rules = append(rules, i.Rule)
			}
		}
	}
	if len(rules) == 0 {
		return ""
	}
	return " (" + strings.Join(rules, ", ") + ")"
}

// validation turns the result of the existing contract validation into a
// fault of the member: invalid, or stale.
func (b *builder) validation(m *member, rep contract.Report, err error) error {
	if err != nil {
		if !softFailure(err) {
			return err
		}
		m.fault(memberReason(err, ReasonContractInvalid), m.id+" cannot be validated: "+errorMessage(err))
		return nil
	}
	if !rep.Valid {
		seen := map[string]bool{}
		var rules []string
		for _, i := range rep.Issues {
			if i.Severity == contract.SeverityError && !seen[i.Rule] {
				seen[i.Rule] = true
				rules = append(rules, i.Rule)
			}
		}
		m.fault(ReasonContractInvalid, m.id+" is not valid in the original vault ("+strings.Join(rules, ", ")+")")
		return nil
	}
	if rep.Stale {
		m.fault(ReasonContractInvalid, m.id+" is stale in the original vault")
	}
	return nil
}

// contractPins checks the guidelines and inputs of the stored contract of a
// member and the reviewer references of its lifecycle.
func (b *builder) contractPins(f *family, m *member, ref contract.Ref) error {
	env := b.opts.Kit.Env
	pair, err := contract.Load(b.ctx, b.s, env.Validator, ref)
	if err != nil {
		if !softFailure(err) {
			return err
		}
		m.fault(memberReason(err, ReasonContractInvalid), m.id+" cannot be loaded: "+errorMessage(err))
		return nil
	}
	switch {
	case pair.FD != nil:
		b.pins(f, m, "contract", pair.FD.Guidelines, pair.FD.Inputs)
	case pair.SDD != nil:
		b.pins(f, m, "contract", pair.SDD.Guidelines, pair.SDD.Inputs)
	}
	lc, _, _, err := contract.LoadLifecycle(b.ctx, b.s, env.Validator, ref)
	if err != nil {
		if !softFailure(err) {
			return err
		}
		m.fault(memberReason(err, ReasonContractInvalid), "the lifecycle of "+m.id+" cannot be loaded: "+errorMessage(err))
		return nil
	}
	if lc == nil {
		return nil
	}
	for i, h := range lc.History {
		if h.Reviewer == nil || h.Reviewer.Ref == nil || !underVault(h.Reviewer.Ref.Path) {
			continue // a reference outside .forgia/ is not touched by the migration
		}
		b.support(f, m, fmt.Sprintf("lifecycle history[%d] reviewer.ref %s", i, h.Reviewer.Ref.Path), h.Reviewer.Ref.Path, h.Reviewer.Ref.SHA256)
	}
	return nil
}

// pins applies the guideline rule: a pinned path under .forgia/ must be a
// carried base file, a recovered architecture file or a context, at that
// path and with the pinned digest. It is never pulled in.
func (b *builder) pins(f *family, m *member, where string, guidelines []contract.Guideline, inputs []contract.Pin) {
	for _, g := range guidelines {
		if underVault(g.Path) {
			b.pin(f, m, where+" guideline "+g.Path, g.Path, g.SHA256)
		}
	}
	for _, in := range inputs {
		if p, isFile := strings.CutPrefix(in.Ref, "file:"); isFile && underVault(p) {
			b.pin(f, m, where+" input "+in.Ref, p, in.SHA256)
		}
	}
}

func (b *builder) pin(f *family, m *member, name, path, sha256 string) {
	current, ok := b.present[path]
	switch {
	case !ok:
		m.fault(ReasonPinsToRebuild, name+": the new vault does not hold this file (it is not a carried base file, a recovered architecture file or a recovered context)")
	case current != sha256:
		m.fault(ReasonPinsToRebuild, name+": the pinned digest differs from the file")
	default:
		if rest, inContexts := strings.CutPrefix(path, contextsDir+"/"); inContexts {
			if context, isContext := strings.CutSuffix(rest, ".yaml"); isContext {
				f.contexts[context] = true
			}
		}
	}
}

// support applies the rule of a lifecycle reviewer reference: the file is
// recovered at the same path with the family when its digest matches, it is a
// regular file that the policy lets Forgia read, and it lies outside the
// categories that are never imported and outside another family.
func (b *builder) support(f *family, m *member, name, path, sha256 string) {
	why := b.supportRefusal(f, path, sha256)
	switch why {
	case "":
		f.support = append(f.support, FileRef{Path: path, SHA256: sha256})
	case supportAlreadyThere:
	default:
		m.fault(ReasonPinsToRebuild, name+": "+why)
	}
}

const supportAlreadyThere = "-"

// supportRefusal returns "" when path can be recovered as a support file of
// f, supportAlreadyThere when the new vault holds it anyway, and otherwise
// why it cannot be recovered.
func (b *builder) supportRefusal(f *family, path, sha256 string) string {
	top, _, _ := strings.Cut(ignoreRel(path), "/")
	if category, never := neverImported[top]; never {
		return "the file is in a category that is never imported (" + category + ")"
	}
	e := b.inv.get(path)
	switch {
	case e == nil:
		return "the file does not exist"
	case e.Denied:
		return "the policy denies reading the file"
	case !e.readable():
		return "it is not a regular file"
	case e.SHA256 != sha256:
		return "the stored digest differs from the file"
	}
	if _, held := b.present[path]; held {
		return supportAlreadyThere
	}
	if strings.HasPrefix(path, f.dir+"/") {
		return supportAlreadyThere // inside the family folder: part of the family
	}
	for id := range b.fams.paired {
		if strings.HasPrefix(path, fdDir+"/"+id+"/") {
			return "the file is inside another family (" + id + ")"
		}
	}
	if what, owned := b.owner[path]; owned {
		return "the file is " + what + ", which this family does not own"
	}
	if _, isTemplate := b.tmpl[path]; isTemplate || strings.Contains(path, "/_templates/") {
		return "the file is a scaffold template"
	}
	rel := ignoreRel(path)
	if isBasePath(path) || path == steeringIgnorePath || strings.HasPrefix(rel, "architecture/") || strings.HasPrefix(rel, "contexts/") {
		return "the file is a base, architecture or context file that the new vault does not hold with these bytes"
	}
	if nested := b.nestedIgnore(path, false); len(nested) > 0 {
		return "an ignore file of its own applies: " + strings.Join(nested, ", ")
	}
	if b.exposed(path) {
		return "the original ignore file excluded the file and the new one would expose it"
	}
	return ""
}

// attemptDocument is the part of a protocol document of an attempt that
// stores a .forgia/ path with a digest.
type attemptDocument struct {
	Guidelines []contract.Guideline `json:"guidelines"`
	Inputs     []contract.Pin       `json:"inputs"`
	Pins       []contract.Pin       `json:"pins"`
	Contract   struct {
		Guidelines []contract.Guideline `json:"guidelines"`
		Inputs     []contract.Pin       `json:"inputs"`
	} `json:"contract"`
	Payload struct {
		Artifacts []pathDigest `json:"artifacts"`
		Changes   []pathDigest `json:"changes"`
		Guides    []pathDigest `json:"guides"`
	} `json:"payload"`
	Bindings struct {
		Artifacts []pathDigest `json:"artifacts"`
	} `json:"bindings"`
}

type pathDigest struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Names of the consumed copies in an attempt directory, as internal/records
// writes them: the bundle, and the directory of the contract copies.
const (
	attemptsDirName = "attempts"
	bundleFileName  = "bundle.json"
	contractDirName = "contract"
)

// attemptDocuments are the protocol documents of one attempt directory, by
// project path, in path order.
type attemptDocuments struct {
	id, dir string
	paths   []string
}

// protocolDocuments returns the documents of the attempts of one SDD from
// which pins are read. The native inventory (records.InventoryOf) is the
// authority for what is an attempt and what is a record (designer decision
// D-3): its attempts, each with the record files that it read, and its
// incomplete attempt directories. Beside the records, an attempt has three
// documents with exact names: bundle.json and the consumed copies of the two
// contracts, contract/<FD-ID>.json and contract/<SDD-ID>.json.
//
// Nothing else in an attempt directory is a protocol document, whatever its
// name or its fields: another file under contract/, a file of evidence, a
// review-00.json, a steering-recheck-000000.json, a directory whose name is
// not an attempt identifier. Such a file is never parsed here. It is a file
// of the paired folder: copied with the family and counted in the head. No
// name pattern of this package decides it.
func protocolDocuments(inv records.Inventory, sddDir, fd, sdd string) []attemptDocuments {
	var out []attemptDocuments
	add := func(id string, recordFiles []records.FileDigest) {
		dir := sddDir + "/" + attemptsDirName + "/" + id
		docs := attemptDocuments{id: id, dir: dir}
		for _, rec := range recordFiles {
			docs.paths = append(docs.paths, rec.Path)
		}
		docs.paths = append(docs.paths, dir+"/"+bundleFileName,
			dir+"/"+contractDirName+"/"+fd+".json", dir+"/"+contractDirName+"/"+sdd+".json")
		sort.Strings(docs.paths)
		out = append(out, docs)
	}
	for _, a := range inv.Attempts {
		add(a.ID, a.Files)
	}
	// An attempt directory without attempt.json holds no record; the copies
	// that an interrupted open left in it are still the consumed copies.
	for _, id := range inv.Incomplete {
		add(id, nil)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// attemptPins checks every .forgia/ path that a protocol document of an
// attempt of the SDD stores with a digest. Inside the family folder the file
// is part of the family. Elsewhere a consumed guideline follows the guideline
// rule and any other path follows the rule of a reviewer reference. The
// stored digest must match in every case.
//
// Only the documents that protocolDocuments names are parsed. Whether the
// records are valid is decided by records.InventoryOf alone; a document that
// does not parse yields no pin here and is judged there.
func (b *builder) attemptPins(f *family, m *member, attempts []attemptDocuments) error {
	for _, attempt := range attempts {
		consumed := map[string]bool{}
		var documents []struct {
			name string
			doc  attemptDocument
		}
		for _, p := range attempt.paths {
			if e := b.inv.get(p); e == nil || !e.readable() {
				continue // absent, denied or not a regular file: no pin can be taken from it
			}
			doc, err := b.read(p, vault.MaxStoredDocumentBytes)
			if err != nil {
				if !softFailure(err) {
					return err
				}
				m.fault(memberReason(err, ReasonRecordsUnverified), p+" cannot be read: "+errorMessage(err))
				continue
			}
			var parsed attemptDocument
			if err := json.Unmarshal(doc.Data, &parsed); err != nil {
				continue // no pin can be taken from it; records.InventoryOf judges the record
			}
			documents = append(documents, struct {
				name string
				doc  attemptDocument
			}{strings.TrimPrefix(p, attempt.dir+"/"), parsed})
			for _, list := range [][]contract.Guideline{parsed.Guidelines, parsed.Contract.Guidelines} {
				for _, g := range list {
					consumed[g.Path] = true
				}
			}
		}
		for _, d := range documents {
			where := "attempt " + attempt.id + " " + d.name
			b.pins(f, m, where, d.doc.Guidelines, append(append([]contract.Pin{}, d.doc.Inputs...), d.doc.Pins...))
			b.pins(f, m, where, d.doc.Contract.Guidelines, d.doc.Contract.Inputs)
			for _, g := range d.doc.Payload.Guides {
				if underVault(g.Path) && g.SHA256 != "" {
					b.pin(f, m, where+" guide "+g.Path, g.Path, g.SHA256)
				}
			}
			stored := append(append(append([]pathDigest{}, d.doc.Payload.Artifacts...), d.doc.Payload.Changes...), d.doc.Bindings.Artifacts...)
			for _, x := range stored {
				if !underVault(x.Path) || x.SHA256 == "" {
					continue
				}
				name := where + " path " + x.Path
				if consumed[x.Path] {
					b.pin(f, m, name, x.Path, x.SHA256) // a reading receipt of a consumed guideline
					continue
				}
				b.support(f, m, name, x.Path, x.SHA256)
			}
		}
	}
	return nil
}
