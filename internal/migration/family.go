package migration

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/forgia-labs/forgia/internal/vault"
)

// FD families. A family is the unit of recovery: one FD, all its SDDs and,
// for a paired FD, its whole folder. It is recovered only when every member
// passes; otherwise every member is manual, each with a reason. Every
// candidate is read on its own with the existing readers, so one bad file
// never fails the listing.

const (
	fdDir  = vault.VaultDir + "/fd"
	sddDir = vault.VaultDir + "/sdd"

	formLegacyFD     = "legacy-fd-file"
	formLegacyNested = "legacy-sdd-nested"
	formLegacyRoot   = "legacy-sdd-root"
	formPairedFD     = "paired-fd-folder"
	formPairedSDD    = "paired-sdd-folder"
	formThreatModel  = "legacy-threat-model"

	layoutLegacy = "legacy"
	layoutPaired = "paired"

	devGuideReference = vault.VaultDir + "/dev-guide/"
)

// reasonOrder ranks the reasons of one member: the first one found in this
// order is the reason of its manual entry.
var reasonOrder = []string{
	ReasonPolicyDenied, ReasonUnsupportedFormat, ReasonAmbiguousID, ReasonParentMismatch, ReasonParentUnreadable,
	ReasonNestedIgnoreFile, ReasonIgnoreWouldExpose, ReasonContractInvalid, ReasonRecordsUnverified,
	ReasonPinsToRebuild, ReasonActiveGuideReference,
}

// terminalLegacySDD are the status values of a legacy SDD that can no longer
// be worked on. Any other value, or none, is active.
var terminalLegacySDD = map[string]bool{string(vault.SDDDone): true, string(vault.SDDCancelled): true}

type fault struct{ reason, detail string }

// member is one FD or SDD of a family: a legacy file, or a paired folder.
type member struct {
	id, kind, form, path string
	files                []string // the leaf entries of the member
	faults               []fault
	rec                  *vault.Record // the parsed legacy document
}

func (m *member) fault(reason, detail string) { m.faults = append(m.faults, fault{reason, detail}) }

// first returns the fault that names the member in the manual list.
func (m *member) first() (fault, bool) {
	for _, r := range reasonOrder {
		var details []string
		for _, f := range m.faults {
			if f.reason == r {
				details = append(details, f.detail)
			}
		}
		if len(details) > 0 {
			return fault{r, strings.Join(details, "; ")}, true
		}
	}
	return fault{}, false
}

type family struct {
	id, layout string
	dir        string // the folder of a paired family
	members    []*member
	notes      []string
	support    []FileRef
	contexts   map[string]bool // context names that its contracts pin
}

type familyState struct {
	legacy map[string][]*member // declared FD id -> legacy FD files
	parsed []*member            // every legacy FD file that parsed
	paired map[string]bool      // FD id -> a paired folder exists
	nested map[string][]*member // FD id -> SDD candidates of .forgia/sdd/<FD>/
	// rootClaims maps an FD id to the SDD ids that root-level legacy SDDs
	// declare for it, with the path of the declaring file.
	rootClaims map[string]map[string]string
	threat     map[string]string // FD id -> path of its threat model
	// namedContexts are the context names pinned by recovered contracts.
	namedContexts map[string]bool
	support       map[string]bool // support files already recovered
}

func sddCandidateName(name string) bool {
	return strings.HasPrefix(name, "SDD-") &&
		(strings.HasSuffix(name, ".md") || strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml"))
}

// leaves returns the leaf entries of e: itself, or everything below it.
func (b *builder) leaves(e *entry) []string {
	if e.leaf() {
		return []string{e.Path}
	}
	var out []string
	for _, c := range b.inv.under(e.Path) {
		if c.leaf() && !c.Outside {
			out = append(out, c.Path)
		}
	}
	return out
}

// families classifies every form below .forgia/fd and .forgia/sdd.
func (b *builder) families() error {
	b.fams = familyState{legacy: map[string][]*member{}, paired: map[string]bool{}, nested: map[string][]*member{},
		rootClaims: map[string]map[string]string{}, threat: map[string]string{}, namedContexts: map[string]bool{}, support: map[string]bool{}}
	if err := b.scanFDs(); err != nil {
		return err
	}
	if err := b.scanSDDs(); err != nil {
		return err
	}
	return b.resolveFamilies()
}

// loadLegacy reads one legacy candidate with the existing reader. A failure
// is a fault of the member, never of the listing.
func (b *builder) loadLegacy(m *member, e *entry, kind vault.DocKind, fd string) error {
	switch {
	case e.Denied:
		m.fault(ReasonPolicyDenied, "the policy denies reading "+e.Path)
		return nil
	case !e.readable():
		m.fault(ReasonUnsupportedFormat, e.Path+" is not a regular file")
		return nil
	}
	doc, err := b.read(e.Path, vault.MaxStoredDocumentBytes)
	if err != nil {
		if !softFailure(err) {
			return err
		}
		if vault.CodeOf(err) == vault.CodePolicyDenied {
			m.fault(ReasonPolicyDenied, "the policy denies reading "+e.Path)
		} else {
			m.fault(ReasonUnsupportedFormat, e.Path+" cannot be read: "+errorMessage(err))
		}
		return nil
	}
	if !utf8.Valid(doc.Data) {
		m.fault(ReasonUnsupportedFormat, e.Path+" is not valid UTF-8")
		return nil
	}
	rec, err := vault.ParseRecord(kind, fd, doc)
	if err != nil {
		m.fault(ReasonUnsupportedFormat, e.Path+" does not parse with the existing reader")
		return nil
	}
	if vault.ValidateID(kind, rec.ID) != nil {
		m.fault(ReasonUnsupportedFormat, e.Path+" declares an id that is not a valid identifier")
		return nil
	}
	m.rec = rec
	return nil
}

func (b *builder) scanFDs() error {
	for _, e := range b.inv.children(fdDir) {
		name := baseName(e.Path)
		switch {
		case name == "_templates":
		case vault.ValidateID(vault.DocFD, name) == nil:
			if e.Kind != vault.KindDir {
				b.owner[e.Path] = "an FD identifier that is not a folder"
				reason := ReasonUnsupportedFormat
				if e.Denied {
					reason = ReasonPolicyDenied
				}
				b.manual(ManualItem{Path: e.Path, ID: name, Kind: "fd", Form: formPairedFD, Reason: reason,
					Detail: "the entry has the name of an FD identifier and is not a directory"}, e.Path)
				continue
			}
			b.fams.paired[name] = true
		case strings.HasPrefix(name, "FD-") && strings.HasSuffix(name, "-threat-model.md"):
			// The FD reader skips this name. The threat-model tool reads
			// exactly .forgia/fd/<FD-ID>-threat-model.md.
			b.owner[e.Path] = "a threat model"
			stem := strings.TrimSuffix(name, "-threat-model.md")
			if vault.ValidateID(vault.DocFD, stem) == nil {
				b.fams.threat[stem] = e.Path
				b.manual(ManualItem{Path: e.Path, ID: stem, Kind: "threat-model", Form: formThreatModel, Reason: ReasonThreatModel,
					Detail: "threat models are not imported; the threat-model tool answers null for " + stem + " until the file is copied back from the backup"}, e.Path)
				continue
			}
			b.manual(ManualItem{Path: e.Path, Kind: "fd", Form: formLegacyFD, Reason: ReasonNameSkippedByReader,
				Detail: "the FD reader skips every name that ends in -threat-model.md, and the threat-model tool reads another path"}, e.Path)
		case strings.HasPrefix(name, "FD-") && strings.HasSuffix(name, ".md"):
			m := &member{kind: "fd", form: formLegacyFD, path: e.Path, files: b.leaves(e)}
			b.owner[e.Path] = "a legacy FD"
			if err := b.loadLegacy(m, e, vault.DocFD, ""); err != nil {
				return err
			}
			if m.rec == nil {
				f, _ := m.first()
				b.manual(ManualItem{Path: e.Path, Kind: "fd", Form: formLegacyFD, Reason: f.reason, Detail: f.detail}, e.Path)
				continue
			}
			m.id = m.rec.ID
			b.fams.legacy[m.id] = append(b.fams.legacy[m.id], m)
			b.fams.parsed = append(b.fams.parsed, m)
		}
	}
	return nil
}

func (b *builder) scanSDDs() error {
	for _, e := range b.inv.children(sddDir) {
		name := baseName(e.Path)
		switch {
		case name == "_templates":
		case e.Kind == vault.KindDir && vault.ValidateID(vault.DocFD, name) == nil:
			if _, seen := b.fams.nested[name]; !seen {
				b.fams.nested[name] = nil
			}
			for _, c := range b.inv.children(e.Path) {
				cn := baseName(c.Path)
				if strings.HasPrefix(cn, "_") || strings.HasPrefix(cn, ".") || !sddCandidateName(cn) {
					continue // the SDD reader does not list it
				}
				m := &member{kind: "sdd", form: formLegacyNested, path: c.Path, files: b.leaves(c)}
				b.owner[c.Path] = "a legacy SDD of " + name
				if err := b.loadLegacy(m, c, vault.DocSDD, name); err != nil {
					return err
				}
				if m.rec != nil {
					m.id = name + "/" + m.rec.ID
					if declared, has := m.rec.Frontmatter["fd"]; has {
						if s, _ := declared.(string); s != name {
							m.fault(ReasonParentMismatch, c.Path+" names another FD in its front matter; the folder is "+name)
						}
					}
				}
				b.fams.nested[name] = append(b.fams.nested[name], m)
			}
		case e.Kind != vault.KindDir && sddCandidateName(name):
			// A root-level legacy SDD: recognised, never relocated. No parent
			// is taken from its name, its title or a date.
			b.owner[e.Path] = "a root-level legacy SDD"
			b.manual(ManualItem{Path: e.Path, Kind: "sdd", Form: formLegacyRoot, Reason: ReasonLayoutWithoutReader,
				Detail: "no reader lists an SDD at the root of .forgia/sdd/; it stays in the backup and is not relocated"}, e.Path)
			if !e.readable() {
				continue
			}
			doc, err := b.read(e.Path, vault.MaxStoredDocumentBytes)
			if err != nil {
				if !softFailure(err) {
					return err
				}
				continue
			}
			if !utf8.Valid(doc.Data) {
				continue
			}
			rec, err := vault.ParseRecord(vault.DocSDD, "", doc)
			if err != nil {
				continue
			}
			if fd := rec.String("fd"); vault.ValidateID(vault.DocFD, fd) == nil {
				if b.fams.rootClaims[fd] == nil {
					b.fams.rootClaims[fd] = map[string]string{}
				}
				b.fams.rootClaims[fd][rec.ID] = e.Path
			}
		}
	}
	return nil
}

// resolveFamilies decides every family, in the order of the FD identifiers.
func (b *builder) resolveFamilies() error {
	// A legacy FD occupies the identifier it declares and the identifier of
	// its file stem. A paired folder whose identifier is occupied that way is
	// in both layouts, and so is the family of the occupying file.
	occupied := map[string]bool{}
	clash := map[string]bool{}
	for _, m := range b.fams.parsed {
		stem := strings.TrimSuffix(baseName(m.path), ".md")
		for id := range b.fams.paired {
			if m.id != id && (stem == id || strings.HasPrefix(stem, id+"-")) {
				occupied[id], clash[m.id] = true, true
			}
		}
	}
	ids := map[string]bool{}
	for id := range b.fams.legacy {
		ids[id] = true
	}
	for id := range b.fams.paired {
		ids[id] = true
	}
	for id := range b.fams.nested {
		ids[id] = true
	}
	for _, id := range sortedKeys(ids) {
		legacy, isPaired, nested := b.fams.legacy[id], b.fams.paired[id], b.fams.nested[id]
		switch {
		case len(legacy) == 0 && !isPaired:
			// A folder .forgia/sdd/<FD>/ for which the FD reader returns no FD.
			for _, m := range nested {
				b.manualMember(m, fault{ReasonParentUnreadable, "the FD reader returns no " + id + "; the SDD is attached to no other FD"})
			}
		case isPaired && (len(legacy) > 0 || occupied[id] || len(nested) > 0):
			cause := fault{ReasonAmbiguousID, id + " exists in the legacy and in the paired layout"}
			if err := b.pairedAmbiguous(id, cause); err != nil {
				return err
			}
			for _, m := range append(append([]*member{}, legacy...), nested...) {
				b.manualMember(m, cause)
			}
		case isPaired:
			if err := b.judgePaired(id); err != nil {
				return err
			}
		case len(legacy) > 1 || clash[id]:
			cause := fault{ReasonAmbiguousID, "more than one document declares or occupies " + id}
			for _, m := range append(append([]*member{}, legacy...), nested...) {
				b.manualMember(m, cause)
			}
		default:
			b.judgeLegacy(id, legacy[0], nested)
		}
	}
	return nil
}

// manualMember lists one member with the given reason.
func (b *builder) manualMember(m *member, f fault) {
	b.manual(ManualItem{Path: m.path, ID: m.id, Kind: m.kind, Form: m.form, Reason: f.reason, Detail: f.detail}, m.path)
}

// settle recovers a family whose members have no fault, or lists every
// member as manual: with its own reason, or with the reason of the member
// that makes the family manual.
func (b *builder) settle(f *family) {
	var cause *fault
	var causePath string
	for _, m := range f.members {
		if own, bad := m.first(); bad {
			cause, causePath = &own, m.path
			break
		}
	}
	if cause != nil {
		for _, m := range f.members {
			own, bad := m.first()
			if !bad {
				own = fault{cause.reason, "the family is manual because of " + causePath + ": " + cause.detail}
			}
			b.manualMember(m, own)
		}
		return
	}
	rec := Recovered{Kind: "fd-family", ID: f.id, Layout: f.layout, Files: []FileRef{}, Notes: f.notes}
	for _, m := range f.members {
		for _, p := range m.files {
			e := b.inv.get(p)
			rec.Files = append(rec.Files, FileRef{Path: p, SHA256: e.SHA256})
			b.disp[p] = dispRecover
		}
	}
	sort.Slice(rec.Files, func(i, j int) bool { return rec.Files[i].Path < rec.Files[j].Path })
	if tm, ok := b.fams.threat[f.id]; ok {
		rec.ThreatModelBackup = backupPath(tm)
	}
	b.plan.Recover = append(b.plan.Recover, rec)
	for name := range f.contexts {
		b.fams.namedContexts[name] = true
	}
	var support []FileRef
	for _, s := range f.support {
		if !b.fams.support[s.Path] {
			b.fams.support[s.Path] = true
			b.disp[s.Path] = dispRecover
			support = append(support, s)
		}
	}
	if len(support) > 0 {
		sort.Slice(support, func(i, j int) bool { return support[i].Path < support[j].Path })
		b.plan.Recover = append(b.plan.Recover, Recovered{Kind: "family-support", ID: f.id, Files: support,
			Notes: []string{"named by a lifecycle reviewer reference or an attempt record of " + f.id + "; recovered at the same path"}})
	}
}

// checkMemberFiles applies the rules that hold for every file of a member:
// a denied or non-regular file, a nested ignore file and a newly exposed path.
func (b *builder) checkMemberFiles(m *member, isDir bool) {
	for _, p := range m.files {
		e := b.inv.get(p)
		switch {
		case e.Denied:
			m.fault(ReasonPolicyDenied, "the policy denies reading "+p)
		case !e.readable():
			m.fault(ReasonUnsupportedFormat, p+" is not a regular file")
		}
	}
	if nested := b.nestedIgnore(m.path, isDir); len(nested) > 0 {
		m.fault(ReasonNestedIgnoreFile, "an ignore file of its own applies: "+strings.Join(nested, ", "))
	}
	if exposed := b.exposedAmong(m.files); len(exposed) > 0 {
		m.fault(ReasonIgnoreWouldExpose, "the original ignore file excluded and the new one would expose: "+strings.Join(exposed, ", "))
	}
}

// judgeLegacy decides a legacy family: one FD file and the SDD candidates of
// its folder.
func (b *builder) judgeLegacy(id string, fd *member, sdds []*member) {
	f := &family{id: id, layout: layoutLegacy, members: append([]*member{fd}, sdds...)}
	seen := map[string]int{}
	for _, m := range sdds {
		if m.rec != nil {
			seen[m.rec.ID]++
		}
	}
	for _, m := range f.members {
		// A member that did not parse already has its fault.
		if m.rec != nil {
			b.checkMemberFiles(m, false)
		}
	}
	for _, m := range sdds {
		if m.rec == nil {
			continue
		}
		if seen[m.rec.ID] > 1 {
			m.fault(ReasonAmbiguousID, fmt.Sprintf("%d SDDs of %s declare %s", seen[m.rec.ID], id, m.rec.ID))
		}
		if root, ok := b.fams.rootClaims[id][m.rec.ID]; ok {
			m.fault(ReasonAmbiguousID, "the root-level file "+root+" declares the same FD and the same SDD id")
		}
		if !guideReference(m.rec) {
			continue
		}
		if terminalLegacySDD[m.rec.String("status")] {
			f.notes = append(f.notes, m.path+" is terminal and refers to a Dev Guide path ("+devGuideReference+"); the new vault holds no Dev Guide")
		} else {
			m.fault(ReasonActiveGuideReference, m.path+" is not terminal and refers to a Dev Guide path ("+devGuideReference+")")
		}
	}
	b.settle(f)
}

// guideReference reports the substring .forgia/dev-guide/ in a parsed
// front-matter or YAML scalar value, or in the Markdown body. A YAML comment
// is not a value.
func guideReference(rec *vault.Record) bool {
	if rec.Format == "yaml" {
		var doc any
		if err := yaml.Unmarshal(rec.Raw, &doc); err != nil {
			return false
		}
		return scalarContains(doc, devGuideReference)
	}
	return scalarContains(rec.Frontmatter, devGuideReference) || strings.Contains(rec.Body, devGuideReference)
}

func scalarContains(v any, needle string) bool {
	switch x := v.(type) {
	case string:
		return strings.Contains(x, needle)
	case []any:
		for _, it := range x {
			if scalarContains(it, needle) {
				return true
			}
		}
	case map[string]any:
		for _, it := range x {
			if scalarContains(it, needle) {
				return true
			}
		}
	case map[any]any:
		for _, it := range x {
			if scalarContains(it, needle) {
				return true
			}
		}
	}
	return false
}
