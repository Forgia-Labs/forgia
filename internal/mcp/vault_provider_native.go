package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	forgia "github.com/forgia-labs/forgia"
	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/steering"
	"github.com/forgia-labs/forgia/internal/vault"
)

// maxContextBytes bounds the authoring context response; rules are never truncated.
const maxContextBytes = 2 << 20

// --- init ---

func (p *VaultProvider) callInit(ctx context.Context, a args) (any, error) {
	if err := a.only("project_name", "document_language"); err != nil {
		return nil, err
	}
	name, err := a.required("project_name")
	if err != nil {
		return nil, err
	}
	lang, err := a.required("document_language")
	if err != nil {
		return nil, err
	}
	res, err := p.store.InitVault(ctx, templateFS(), name, lang)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"created": res.Created, "path": vault.VaultDir, "ready": true}
	if len(res.Warnings) > 0 {
		out["warnings"] = res.Warnings
	}
	return out, nil
}

// --- authoring context ---

var architectureFiles = []string{
	"system-context.yaml", "containers.yaml", "technology-decisions.yaml",
	"quality-attributes.yaml", "constraints.yaml", "glossary.yaml",
}

// devGuideDir is the Dev Guide of an unmanaged vault. In a managed vault
// nothing below it is listed or read.
const devGuideDir = vault.VaultDir + "/dev-guide"

func (p *VaultProvider) callContext(ctx context.Context, a args) (any, error) {
	if err := a.only("kind", "guides"); err != nil {
		return nil, err
	}
	kind, err := a.required("kind")
	if err != nil {
		return nil, err
	}
	managed, err := steering.ManagedVault(p.store)
	if err != nil {
		return nil, err
	}
	var refs []string
	if a.has("guides") {
		if !managed {
			return nil, invalid("guides applies only to a managed vault (one with %s)", steering.ProjectManifestPath)
		}
		if refs, err = a.guideRefs(); err != nil {
			return nil, err
		}
	}
	v := vault.VaultDir
	type item struct {
		rel      string
		required bool
	}
	items := []item{{v + "/constitution.md", true}, {v + "/guardrails/deny.toml", true}}
	if !managed {
		for _, dir := range []string{devGuideDir, devGuideDir + "/principles", devGuideDir + "/lang"} {
			names, err := p.markdownIn(ctx, dir)
			if err != nil {
				return nil, err
			}
			for _, n := range names {
				items = append(items, item{path.Join(dir, n), true})
			}
		}
	}
	switch kind {
	case "architecture":
		for _, f := range architectureFiles {
			items = append(items, item{v + "/architecture/" + f, true})
		}
		items = append(items, item{v + "/contexts/_template.yaml", true})
		names, err := p.artifacts().ContextNames(ctx, p.store)
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			items = append(items, item{v + "/contexts/" + n + ".yaml", true})
		}
	case "fd", "sdd":
		dir := v + "/" + kind + "/_templates"
		entries, err := p.store.ReadDir(ctx, dir)
		if err != nil {
			return nil, vault.Errorf(vault.CodeInvalidInput, "required %s templates are missing or unreadable", kind)
		}
		n := 0
		for _, e := range entries {
			if e.Kind == vault.KindSymlink {
				return nil, vault.Errorf(vault.CodeConflict, "symlinks are not permitted in %s", dir)
			}
			if e.Kind == vault.KindFile {
				items = append(items, item{path.Join(dir, e.Name), true})
				n++
			}
		}
		if n == 0 {
			return nil, vault.Errorf(vault.CodeInvalidInput, "required %s templates are missing", kind)
		}
	case "contract":
		// constitution, deny policy and guides are already listed; the five
		// embedded v1 schemas follow from the binary (no stored revision file).
	default:
		return nil, invalid("kind must be architecture, fd, sdd or contract")
	}

	// Managed vault: the verified index first (the integrity read of every
	// indexed guide), then the named refs against it. A failed resolve or an
	// unknown ref ends the call before any document is collected.
	var (
		index steering.GuideIndex
		named []steering.GuideEntry
	)
	if managed {
		if index, err = p.guides.Index(ctx, p.store); err != nil {
			return nil, err
		}
		if named, err = index.Select(refs); err != nil {
			return nil, err
		}
	}

	docs := make([]map[string]any, 0, len(items)+len(named))
	total := 0
	var constitution []byte
	for _, it := range items {
		doc, err := p.store.ReadFile(ctx, it.rel, maxContextBytes+1)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(doc.Data) {
			return nil, vault.Errorf(vault.CodeUnsupportedFormat, "context document %s is not valid UTF-8", it.rel)
		}
		if total += len(doc.Data); total > maxContextBytes {
			return nil, vault.Errorf(vault.CodeInvalidInput, "authoring context exceeds 2 MiB; nothing was truncated")
		}
		if it.rel == v+"/constitution.md" {
			constitution = doc.Data
		}
		docs = append(docs, map[string]any{"path": doc.Path, "content": string(doc.Data), "revision": doc.Revision})
	}
	if kind == "contract" {
		extra, err := schemaDocuments()
		if err != nil {
			return nil, err
		}
		for _, d := range extra {
			if total += len(d.content); total > maxContextBytes {
				return nil, vault.Errorf(vault.CodeInvalidInput, "authoring context exceeds 2 MiB; nothing was truncated")
			}
			docs = append(docs, map[string]any{"path": d.path, "content": d.content, "revision": vault.Revision([]byte(d.content))})
		}
	}
	// The named guides, in the order named: the size the index states is
	// counted before the one content read of each guide, so a guide that does
	// not fit is never read for its content.
	for _, entry := range named {
		if entry.Size > maxContextBytes || total+int(entry.Size) > maxContextBytes {
			return nil, vault.Errorf(vault.CodeInvalidInput, "authoring context exceeds 2 MiB; nothing was truncated")
		}
		total += int(entry.Size)
		doc, err := p.guides.Content(ctx, p.store, entry, maxContextBytes+1)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(doc.Data) {
			return nil, vault.Errorf(vault.CodeUnsupportedFormat, "context document %s is not valid UTF-8", entry.Path)
		}
		docs = append(docs, map[string]any{"path": doc.Path, "content": string(doc.Data), "revision": doc.Revision})
	}
	name, lang, err := vault.ConstitutionMetadata(constitution)
	if err != nil {
		return nil, vault.Errorf(vault.CodeUnsupportedFormat, "constitution metadata is invalid")
	}
	out := map[string]any{"documents": docs, "project_name": name, "document_language": lang}
	if managed {
		out["steering"] = index
		// A Dev Guide left in a managed vault is not read; only the existence
		// of the directory entry is tested.
		left, err := p.store.Exists(devGuideDir)
		if err != nil && vault.CodeOf(err) != vault.CodeConflict { // a conflict: an entry of another type is there
			return nil, err
		}
		if left || err != nil {
			out["warnings"] = []string{"the managed vault still holds " + devGuideDir + "/, which is not read or listed; run `forgia migration plan`"}
		}
	}
	return out, nil
}

// guideRefs reads the optional guides argument: an array of at most
// steering.MaxContextGuides ref strings, none twice.
func (a args) guideRefs() ([]string, error) {
	raw, ok := a.m["guides"].([]any)
	if !ok {
		return nil, invalid("guides must be an array of guide ref strings")
	}
	if len(raw) > steering.MaxContextGuides {
		return nil, invalid("guides names more than %d guides", steering.MaxContextGuides)
	}
	refs := make([]string, 0, len(raw))
	for _, v := range raw {
		s, ok := v.(string)
		if !ok {
			return nil, invalid("guides must be an array of guide ref strings")
		}
		refs = append(refs, s)
	}
	return refs, steering.CheckGuideRefs(refs)
}

type schemaDoc struct{ path, content string }

// schemaDocuments returns the embedded v1 schemas in name order.
func schemaDocuments() ([]schemaDoc, error) {
	fsys := forgia.SchemasFS()
	names, err := fs.Glob(fsys, "*.schema.json")
	if err != nil {
		return nil, vault.Errorf(vault.CodeIO, "list embedded schemas")
	}
	sort.Strings(names)
	var out []schemaDoc
	for _, n := range names {
		b, err := fs.ReadFile(fsys, n)
		if err != nil {
			return nil, vault.Errorf(vault.CodeIO, "read embedded schema")
		}
		out = append(out, schemaDoc{path: "schemas/v1/" + n, content: string(b)})
	}
	return out, nil
}

// markdownIn lists regular .md files of an optional directory (absent is fine).
func (p *VaultProvider) markdownIn(ctx context.Context, dir string) ([]string, error) {
	entries, err := p.store.ReadDir(ctx, dir)
	if err != nil {
		if vault.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !strings.HasSuffix(e.Name, ".md") {
			continue
		}
		if e.Kind != vault.KindFile {
			return nil, vault.Errorf(vault.CodeConflict, "%s/%s is not a regular file", dir, e.Name)
		}
		out = append(out, e.Name)
	}
	return out, nil
}

// --- validate ---

var sddPathPattern = regexp.MustCompile(`^\.forgia/sdd/(FD-[A-Za-z0-9]{1,10})/(SDD-[^/]+\.md)$`)

var requiredSections = []string{
	"## Scope", "## Interfaces", "## Constraints", "## Test Requirements",
	"## Acceptance Criteria", "## Context", "## Constitution Check", "## Work Log",
}

func entry(category, format string, a ...any) map[string]any {
	return map[string]any{"category": category, "message": fmt.Sprintf(format, a...)}
}

func (p *VaultProvider) callValidate(ctx context.Context, a args) (any, error) {
	if p.authoring() {
		if err := a.only("path", "fd"); err != nil {
			return nil, err
		}
	}
	rel, err := a.str("path")
	if err != nil {
		return nil, err
	}
	fdID, err := a.str("fd")
	if err != nil {
		return nil, err
	}
	if rel == "" && fdID == "" {
		return nil, invalid("either path or fd is required")
	}

	var recs []*vault.Record
	if fdID != "" {
		if err := vault.ValidateID(vault.DocFD, fdID); err != nil {
			return nil, err
		}
		if isPaired, err := p.pairedGuard(ctx, p.store, fdID); err != nil {
			return nil, err
		} else if isPaired {
			return nil, pairedRefusal(fdID, "legacy validate cannot validate it", repairValidate)
		}
		fds, err := vault.ListFDs(ctx, p.store)
		if err != nil {
			return nil, err
		}
		if _, err := vault.FindUnique(fds, vault.DocFD, fdID); err != nil {
			return nil, err
		}
		if recs, err = vault.ListSDDs(ctx, p.store, fdID, p.authoring()); err != nil {
			return nil, err
		}
		if len(recs) == 0 {
			return nil, invalid("no SDD files found for %s", fdID)
		}
	} else {
		if !p.authoring() && !strings.HasPrefix(rel, vault.VaultDir+"/") {
			rel = vault.VaultDir + "/" + rel
		}
		if pfd, _, ok := vault.PairedPathIDs(rel); ok {
			if isPaired, err := p.pairedGuard(ctx, p.store, pfd); err != nil {
				return nil, err
			} else if isPaired {
				return nil, pairedRefusal(pfd, "legacy validate cannot validate its files", repairValidate)
			}
		}
		m := sddPathPattern.FindStringSubmatch(rel)
		if m == nil {
			return nil, invalid("path must be a canonical project-relative Markdown SDD path such as .forgia/sdd/FD-001/SDD-001.md")
		}
		doc, err := p.store.ReadFile(ctx, rel, vault.MaxStoredDocumentBytes)
		if err != nil {
			return nil, err
		}
		rec, err := vault.ParseRecord(vault.DocSDD, m[1], doc)
		if err != nil {
			return map[string]any{"files": []map[string]any{{
				"file": path.Base(rel), "path": rel, "revision": doc.Revision, "valid": false,
				"errors": []map[string]any{entry("frontmatter", "missing or invalid YAML frontmatter, or no id")},
			}}, "limitations": p.limitations()}, nil
		}
		recs = []*vault.Record{rec}
	}

	files := make([]map[string]any, 0, len(recs))
	for _, r := range recs {
		errs, err := p.validateSDD(ctx, r)
		if err != nil {
			return nil, err
		}
		f := map[string]any{"file": path.Base(r.Path), "path": r.Path, "revision": r.Revision, "valid": len(errs) == 0}
		if len(errs) > 0 {
			f["errors"] = errs
		}
		files = append(files, f)
	}
	return map[string]any{"files": files, "limitations": p.limitations()}, nil
}

func (p *VaultProvider) limitations() []string {
	l := []string{
		"structural checks only: required frontmatter, sections, parent existence and context paths",
		"no semantic completeness, review or acceptance is inferred",
	}
	if p.authoring() {
		l = append(l, "no knowledge provider is consulted")
	}
	return l
}

func (p *VaultProvider) validateSDD(ctx context.Context, r *vault.Record) ([]map[string]any, error) {
	var errs []map[string]any
	for _, f := range []string{"id", "fd", "title", "status"} {
		if r.String(f) == "" {
			errs = append(errs, entry("frontmatter", "missing required field: %s", f))
		}
	}
	lines := map[string]bool{}
	for _, l := range strings.Split(r.Body, "\n") {
		lines[strings.TrimRight(l, " \t\r")] = true
	}
	for _, s := range requiredSections {
		if !lines[s] {
			errs = append(errs, entry("section", "missing required section: %s", s))
		}
	}
	if parent := r.String("fd"); parent != "" {
		fds, err := vault.ListFDs(ctx, p.store)
		if err != nil {
			return nil, err
		}
		if _, err := vault.FindUnique(fds, vault.DocFD, parent); err != nil {
			if c := vault.CodeOf(err); c != vault.CodeInvalidInput && c != vault.CodeConflict {
				return nil, err
			}
			errs = append(errs, entry("reference", "parent FD %q does not resolve to exactly one document", parent))
		}
	}
	for _, ref := range extractContextFileRefs(r.Body) {
		if path.IsAbs(ref) || !validRel(ref) {
			errs = append(errs, entry("context", "context path %q is not a safe project-relative path", ref))
			continue
		}
		if err := p.store.CheckRead(ref); err != nil {
			if vault.CodeOf(err) != vault.CodePolicyDenied {
				return nil, err
			}
			errs = append(errs, entry("guardrail", "context path %q is denied by the guardrails policy", ref))
			continue
		}
		if p.registry != nil {
			p.verifyContextPathKG(ctx, ref, &errs)
			continue
		}
		p.verifyContextPathFS(ref, &errs)
	}
	return errs, nil
}

func validRel(p string) bool {
	return p != "" && !strings.ContainsAny(p, "\\\x00") && path.Clean(p) == p && !strings.HasPrefix(p, "../") && p != ".."
}

func (p *VaultProvider) verifyContextPathFS(ref string, errs *[]map[string]any) {
	ok, err := p.store.Exists(ref)
	switch {
	case err != nil:
		*errs = append(*errs, entry("context", "context path %q cannot be checked safely", ref))
	case !ok:
		*errs = append(*errs, entry("context", "context path %q not found on filesystem", ref))
	}
}

// verifyContextPathKG consults the knowledge provider (ordinary mode only) and
// falls back to the filesystem check when it is unavailable.
func (p *VaultProvider) verifyContextPathKG(ctx context.Context, ref string, errs *[]map[string]any) {
	kgCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	result, err := p.registry.Call(kgCtx, "forgia_code_search", map[string]any{"query": ref})
	if err != nil {
		p.verifyContextPathFS(ref, errs)
		return
	}
	if m, ok := result.(map[string]any); ok {
		if count, _ := m["count"].(float64); count == 0 {
			*errs = append(*errs, entry("context", "context path %q not found in codebase", ref))
		}
	}
}

// extractContextFileRefs extracts backticked paths from the "## Context" section.
func extractContextFileRefs(body string) []string {
	idx := strings.Index(body, "## Context")
	if idx < 0 {
		return nil
	}
	section := body[idx:]
	if next := strings.Index(section[1:], "\n## "); next > 0 {
		section = section[:next+1]
	}
	var refs []string
	for _, line := range strings.Split(section, "\n") {
		start, end := strings.Index(line, "`"), strings.LastIndex(line, "`")
		if start < 0 || start >= end {
			continue
		}
		ref := line[start+1 : end]
		if !strings.HasPrefix(ref, "http") && !strings.Contains(ref, " ") {
			refs = append(refs, ref)
		}
	}
	return refs
}

// --- ordinary-only: status, threat model, enrichment ---

func (p *VaultProvider) callThreatModelGet(ctx context.Context, a args) (any, error) {
	fdID, err := p.fdID(a, "fd")
	if err != nil {
		return nil, err
	}
	doc, err := p.store.ReadFile(ctx, fmt.Sprintf("%s/fd/%s-threat-model.md", vault.VaultDir, fdID), 4<<20)
	if err != nil {
		if vault.IsNotFound(err) {
			return map[string]any{"fd": fdID, "content": nil}, nil
		}
		return nil, err
	}
	return map[string]any{"fd": fdID, "content": string(doc.Data)}, nil
}

func (p *VaultProvider) callStatus(ctx context.Context, _ args) (any, error) {
	fds, err := vault.ListFDs(ctx, p.store)
	if err != nil {
		return nil, err
	}
	items := []map[string]any{}
	for _, fd := range fds {
		sdds, err := vault.ListSDDs(ctx, p.store, fd.ID, false)
		if err != nil {
			return nil, err
		}
		sddItems := []map[string]any{}
		for _, s := range sdds {
			sddItems = append(sddItems, map[string]any{"id": s.ID, "title": s.String("title"), "status": s.String("status")})
		}
		items = append(items, map[string]any{
			"id": fd.ID, "title": fd.String("title"), "status": fd.String("status"),
			"priority": fd.String("priority"), "author": fd.String("author"), "path": fd.Path, "sdds": sddItems,
		})
	}
	paired, err := p.pairedFDs(ctx, p.store)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"fds": items}
	if len(paired) > 0 {
		env, err := p.env()
		if err != nil {
			return nil, err
		}
		ids := make([]string, 0, len(paired))
		for _, it := range paired {
			ids = append(ids, it.Ref.ID())
		}
		conflicts := vault.PairedConflicts(fds, ids)
		counts := map[string]int{}
		for _, it := range paired {
			sdds, err := contract.ListSDDs(ctx, p.store, env, it.Ref.FD)
			if err != nil {
				return nil, err
			}
			sddItems := []map[string]any{}
			for _, s := range sdds {
				sddItems = append(sddItems, pairedItemMap(s))
			}
			m := pairedItemMap(it)
			m["sdds"] = sddItems
			if slices.Contains(conflicts, it.Ref.ID()) {
				m["ambiguous_id"] = true
			}
			counts[it.Status.Value]++
			items = append(items, m)
		}
		out["fds"] = items
		out["paired_counts"] = counts
	}
	if arch := p.archivedCounts(ctx); arch != nil {
		out["archived"] = arch
	}
	if tasks := p.readOPSTasks(ctx); len(tasks) > 0 {
		out["ops_tasks"] = tasks
	}
	if logs := p.readExecLogs(ctx); len(logs) > 0 {
		out["exec_logs"] = logs
	}
	if p.registry != nil {
		kgCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if stats, err := p.registry.Call(kgCtx, "forgia_code_list_projects", nil); err == nil && stats != nil {
			out["knowledge"] = stats
		}
	}
	return out, nil
}

// readOPSTasks and readExecLogs are optional dashboard sections: unreadable or
// policy-denied entries are omitted, never disclosed.
func (p *VaultProvider) readOPSTasks(ctx context.Context) []map[string]any {
	dir := vault.VaultDir + "/ops/active"
	entries, err := p.store.ReadDir(ctx, dir)
	if err != nil {
		return nil
	}
	var tasks []map[string]any
	for _, e := range entries {
		if e.Kind != vault.KindFile || !strings.HasPrefix(e.Name, "OPS-") || !strings.HasSuffix(e.Name, ".md") {
			continue
		}
		doc, err := p.store.ReadFile(ctx, path.Join(dir, e.Name), 1<<20)
		if err != nil {
			continue
		}
		if fm, err := vault.FrontmatterOf(doc.Data); err == nil && len(fm) > 0 {
			tasks = append(tasks, fm)
		}
	}
	return tasks
}

func (p *VaultProvider) readExecLogs(ctx context.Context) []map[string]any {
	dir := vault.VaultDir + "/logs"
	entries, err := p.store.ReadDir(ctx, dir)
	if err != nil {
		return nil
	}
	var logs []map[string]any
	for _, e := range entries {
		if e.Kind != vault.KindFile || !strings.HasPrefix(e.Name, "exec-") || !strings.HasSuffix(e.Name, ".json") {
			continue
		}
		doc, err := p.store.ReadFile(ctx, path.Join(dir, e.Name), 1<<20)
		if err != nil {
			continue
		}
		var m map[string]any
		if json.Unmarshal(doc.Data, &m) == nil {
			logs = append(logs, m)
		}
	}
	sort.Slice(logs, func(i, j int) bool {
		si, _ := logs[i]["started"].(string)
		sj, _ := logs[j]["started"].(string)
		return si > sj
	})
	if len(logs) > 10 {
		logs = logs[:10]
	}
	return logs
}

func (p *VaultProvider) enrichFDWithKG(ctx context.Context, title string) map[string]any {
	kgCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out := map[string]any{}
	if r, err := p.registry.Call(kgCtx, "forgia_code_arch_init", nil); err == nil {
		out["architecture"] = r
	}
	if r, err := p.registry.Call(kgCtx, "forgia_code_search", map[string]any{"query": title}); err == nil {
		out["interfaces"] = r
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (p *VaultProvider) enrichSDDWithKG(ctx context.Context, title string) map[string]any {
	kgCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out := map[string]any{}
	if r, err := p.registry.Call(kgCtx, "forgia_code_blast_radius", map[string]any{"scope": title}); err == nil {
		out["blast_radius"] = r
	}
	if r, err := p.registry.Call(kgCtx, "forgia_code_search", map[string]any{"query": title}); err == nil {
		out["context_paths"] = r
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
