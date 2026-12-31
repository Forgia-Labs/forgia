package migration

import (
	"bytes"
	"errors"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Architecture files and contexts. Both are judged with the write validation
// of the authoring tools, through the validation-only wrappers of
// internal/vault; no write path is called. The rules that can drop a file
// before its content matters (policy_denied, nested_ignore_file,
// ignore_would_expose) are applied first, so that a family pinning a dropped
// file is judged against the final set.

const (
	contextsDir        = vault.VaultDir + "/contexts"
	contextTemplate    = contextsDir + "/_template.yaml"
	containersSlot     = vault.VaultDir + "/architecture/containers.yaml"
	legacySystemPath   = vault.VaultDir + "/architecture/system.yaml"
	legacyContextsPath = vault.VaultDir + "/architecture/contexts"
)

// contextCandidate is a context file that passed every check: it is
// available to families, and recovered once something names it.
type contextCandidate struct {
	name, path, sha256 string
}

type archState struct {
	// containers holds the bytes of containers.yaml when it is recovered.
	containers []byte
	contexts   map[string]*contextCandidate
}

// errorMessage returns the client message of a validation error, which never
// contains more of the document than a field name.
func errorMessage(err error) string {
	var e *vault.Error
	if errors.As(err, &e) {
		return e.Message
	}
	return "invalid"
}

// architecture judges the six architecture files, each on its own, and the
// legacy architecture files.
func (b *builder) architecture() error {
	for _, rel := range vault.ArchitecturePaths {
		p := vaultPrefix + rel
		placeholder, hasPlaceholder := b.tmpl[p]
		e := b.inv.get(p)
		if e == nil {
			if hasPlaceholder {
				b.scaffold(p)
			}
			continue
		}
		item := ManualItem{Path: p, Kind: "architecture", Form: "architecture-slot"}
		var data []byte
		switch {
		case e.Denied:
			item.Reason, item.Detail = ReasonPolicyDenied, "the policy denies reading the file"
		case !e.readable():
			item.Reason, item.Detail = ReasonArchitectureInvalid, "the slot is not a regular file"
		case hasPlaceholder && e.SHA256 == vault.Revision(placeholder):
			// Equal to the scaffold placeholder: it needs no recovery.
			b.disp[p] = dispIdentical
			continue
		default:
			if nested := b.nestedIgnore(p, false); len(nested) > 0 {
				item.Reason, item.Detail = ReasonNestedIgnoreFile, "the directory holds its own ignore file: "+strings.Join(nested, ", ")
				break
			}
			if b.exposed(p) {
				item.Reason, item.Detail = ReasonIgnoreWouldExpose, "the original ignore file excluded this file and the ignore file of the new vault does not"
				break
			}
			doc, err := b.read(p, vault.MaxStoredDocumentBytes)
			if err != nil {
				if !softFailure(err) {
					return err
				}
				item.Reason, item.Detail = ReasonArchitectureInvalid, errorMessage(err)
				break
			}
			if verr := vault.ValidateArchitectureContent(rel, doc.Data); verr != nil {
				item.Reason, item.Detail = ReasonArchitectureInvalid, errorMessage(verr)
				break
			}
			data = doc.Data
		}
		if item.Reason != "" {
			b.manual(item, p)
			if hasPlaceholder {
				b.scaffold(p) // the new vault holds the placeholder for this slot
			}
			continue
		}
		b.plan.Recover = append(b.plan.Recover, Recovered{Kind: "architecture", Files: []FileRef{{Path: p, SHA256: e.SHA256}}})
		b.disp[p] = dispRecover
		b.present[p] = e.SHA256
		if p == containersSlot {
			b.arch.containers = data
		}
	}
	return b.legacyArchitecture()
}

// legacyArchitecture lists architecture/system.yaml and the files below
// architecture/contexts/. One with content is manual; an empty one is only
// counted. Neither changes the judgement of the six files.
func (b *builder) legacyArchitecture() error {
	var legacy []*entry
	if e := b.inv.get(legacySystemPath); e != nil {
		legacy = append(legacy, e)
	}
	for _, e := range b.inv.under(legacyContextsPath) {
		if e.leaf() {
			legacy = append(legacy, e)
		}
	}
	for _, e := range legacy {
		b.owner[e.Path] = "legacy architecture"
		if e.Denied || !e.leaf() {
			continue // a denied file is listed by the final sweep; a directory in place of system.yaml is not a legacy file
		}
		item := ManualItem{Path: e.Path, Kind: "architecture", Form: "legacy-architecture-file", Reason: ReasonLegacyArchitecture}
		if !e.readable() {
			item.Detail = "the legacy entry is not a regular file"
			b.manual(item, e.Path)
			continue
		}
		if e.Size == 0 {
			b.disp[e.Path] = CategoryLegacyArchitecture
			continue
		}
		doc, err := b.read(e.Path, vault.MaxStoredDocumentBytes)
		if err != nil {
			if !softFailure(err) {
				return err
			}
			item.Detail = "the legacy file cannot be read: " + errorMessage(err)
			b.manual(item, e.Path)
			continue
		}
		if len(bytes.TrimSpace(doc.Data)) == 0 {
			b.disp[e.Path] = CategoryLegacyArchitecture
			continue
		}
		item.Detail = "a legacy architecture file with content stays in the backup"
		b.manual(item, e.Path)
	}
	return nil
}

// contexts judges every context file. A valid one counts as available; it is
// recovered later, when the recovered containers.yaml or a recovered contract
// names it.
func (b *builder) contexts() error {
	b.arch.contexts = map[string]*contextCandidate{}
	for _, e := range b.inv.children(contextsDir) {
		if e.Path == contextTemplate || e.Kind == vault.KindDir {
			continue
		}
		name, isContext := strings.CutSuffix(baseName(e.Path), ".yaml")
		if !isContext {
			continue
		}
		b.owner[e.Path] = "context"
		item := ManualItem{Path: e.Path, ID: name, Kind: "context", Form: "context-file"}
		switch {
		case e.Denied:
			item.Reason, item.Detail = ReasonPolicyDenied, "the policy denies reading the file"
		case !e.readable():
			item.Reason, item.Detail = ReasonContextInvalid, "the context is not a regular file"
		default:
			if nested := b.nestedIgnore(e.Path, false); len(nested) > 0 {
				item.Reason, item.Detail = ReasonNestedIgnoreFile, "the directory holds its own ignore file: "+strings.Join(nested, ", ")
				break
			}
			if b.exposed(e.Path) {
				item.Reason, item.Detail = ReasonIgnoreWouldExpose, "the original ignore file excluded this file and the ignore file of the new vault does not"
				break
			}
			doc, err := b.read(e.Path, vault.MaxStoredDocumentBytes)
			if err != nil {
				if !softFailure(err) {
					return err
				}
				item.Reason, item.Detail = ReasonContextInvalid, errorMessage(err)
				break
			}
			if verr := vault.ValidateContextContent(name, doc.Data); verr != nil {
				item.Reason, item.Detail = ReasonContextInvalid, errorMessage(verr)
			}
		}
		if item.Reason != "" {
			b.manual(item, e.Path)
			continue
		}
		b.arch.contexts[name] = &contextCandidate{name: name, path: e.Path, sha256: e.SHA256}
		b.present[e.Path] = e.SHA256
	}
	return nil
}

// recoverContexts recovers the available contexts that are named by the
// recovered containers.yaml (containers[].bounded_context) or by a guideline
// or input path of a recovered contract. The others are manual.
func (b *builder) recoverContexts() error {
	named := map[string]bool{}
	if b.arch.containers != nil {
		var doc struct {
			Containers []struct {
				BoundedContext string `yaml:"bounded_context"`
			} `yaml:"containers"`
		}
		if err := yaml.Unmarshal(b.arch.containers, &doc); err == nil {
			for _, c := range doc.Containers {
				named[c.BoundedContext] = true
			}
		}
	}
	for name := range b.fams.namedContexts {
		named[name] = true
	}
	names := sortedKeys(b.arch.contexts)
	sort.Strings(names)
	for _, name := range names {
		c := b.arch.contexts[name]
		if named[name] {
			b.plan.Recover = append(b.plan.Recover, Recovered{Kind: "context", ID: name, Files: []FileRef{{Path: c.path, SHA256: c.sha256}}})
			b.disp[c.path] = dispRecover
			continue
		}
		delete(b.present, c.path)
		b.manual(ManualItem{Path: c.path, ID: name, Kind: "context", Form: "context-file", Reason: ReasonContextUnreferenced,
			Detail: "valid, but neither the recovered containers.yaml nor a recovered contract names it"}, c.path)
	}
	return nil
}
