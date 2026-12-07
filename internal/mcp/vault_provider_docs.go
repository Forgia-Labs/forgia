package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// --- paired layout (read side and refusals) ---

func pairedPath(fd string) string { return vault.VaultDir + "/fd/" + fd }

// pairedRefusal is the precondition_failed of a legacy tool on a paired ID.
func pairedRefusal(fd, what, repair string) error {
	return &contract.PreconditionError{Details: []contract.Issue{{
		Rule: "paired_layout", Severity: contract.SeverityError, Path: pairedPath(fd),
		Message: fmt.Sprintf("%s is a paired contract; %s", fd, what), Repair: repair,
	}}}
}

const (
	repairUpdate   = "use contract_update (content) or lifecycle_set (status)"
	repairCreate   = "use contract_create"
	repairValidate = "use contract_validate"
)

func crossLayout(id string) error {
	return vault.Errorf(vault.CodeConflict, "%s exists in the legacy and the paired layout; resolve the duplicate identity first", id)
}

// pairedGuard reports whether fd is a paired FD folder. An FD that also exists
// in the legacy layout is a conflict, never a choice.
func (p *VaultProvider) pairedGuard(ctx context.Context, r vault.Reader, fd string) (bool, error) {
	ids, err := vault.PairedFDIDs(ctx, r)
	if err != nil {
		return false, err
	}
	if !slices.Contains(ids, fd) {
		return false, nil
	}
	fds, err := vault.ListFDs(ctx, r)
	if err != nil {
		return false, err
	}
	if vault.IDOccupied(fds, fd) {
		return false, crossLayout(fd)
	}
	return true, nil
}

// pairedItemMap renders a paired listing item.
func pairedItemMap(it contract.Item) map[string]any {
	m := map[string]any{
		"id": it.Ref.ID(), "title": it.Title, "status": it.Status.Value,
		"layout": vault.LayoutPaired, "path": it.MarkdownPath, "contract_path": it.Path,
		"revision": it.ContractRevision, "markdown_revision": it.MarkdownRevision, "author": it.Author,
	}
	if len(it.Status.Flags) > 0 {
		m["flags"] = it.Status.Flags
	}
	if it.Ref.Kind == vault.DocSDD {
		m["fd"] = it.Ref.FD
	}
	return m
}

// pairedFDs returns the paired FD items; env is only built when a folder exists.
func (p *VaultProvider) pairedFDs(ctx context.Context, r vault.Reader) ([]contract.Item, error) {
	ids, err := vault.PairedFDIDs(ctx, r)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	env, err := p.env()
	if err != nil {
		return nil, err
	}
	return contract.ListFDs(ctx, p.store, env)
}

// pairedDoc is the fd_get/sdd_get result of a paired item: the listing keys plus
// the parsed frontmatter and the body of the Markdown.
func (p *VaultProvider) pairedDoc(ctx context.Context, ref contract.Ref) (map[string]any, error) {
	env, err := p.env()
	if err != nil {
		return nil, err
	}
	v, err := contract.PairView(ctx, p.store, env, ref)
	if err != nil {
		return nil, err
	}
	title := ""
	if c, ok := v["contract"].(map[string]any); ok {
		title, _ = c["title"].(string)
	}
	st, _ := v["status"].(map[string]any)
	m := map[string]any{
		"id": ref.ID(), "title": title, "status": st["value"], "layout": vault.LayoutPaired,
		"path": v["markdown_path"], "contract_path": v["path"], "revision": v["contract_revision"],
		"markdown_revision": v["markdown_revision"], "author": v["author"],
	}
	if fl, _ := st["flags"].([]string); len(fl) > 0 {
		m["flags"] = fl
	}
	if ref.Kind == vault.DocSDD {
		m["fd"] = ref.FD
	}
	md, _ := v["markdown"].(string)
	m["frontmatter"], m["body"] = map[string]any{}, md
	if rec, err := vault.ParseRecord(ref.Kind, ref.FD, vault.Document{Path: ref.Paths().Markdown, Data: []byte(md), Revision: fmt.Sprint(v["markdown_revision"])}); err == nil {
		m["frontmatter"], m["body"] = rec.Frontmatter, rec.Body
	}
	return m, nil
}

// recOccupiesAny reports whether a legacy record declares or is named by one of ids.
func recOccupiesAny(r *vault.Record, ids []string) bool {
	for _, id := range ids {
		if vault.IDOccupied([]*vault.Record{r}, id) {
			return true
		}
	}
	return false
}

// filteredWith lists legacy records (as filtered does) followed by the paired
// items matching status; items present in both layouts carry ambiguous_id.
func filteredWith(recs []*vault.Record, paired []contract.Item, status string) []map[string]any {
	ids := make([]string, 0, len(paired))
	for _, it := range paired {
		ids = append(ids, it.Ref.ID())
	}
	conflicts := vault.PairedConflicts(recs, ids)
	items := []map[string]any{}
	for _, r := range recs {
		if status == "" || r.String("status") == status {
			m := listItem(r)
			if len(conflicts) > 0 && recOccupiesAny(r, conflicts) {
				m["ambiguous_id"] = true
			}
			items = append(items, m)
		}
	}
	for _, it := range paired {
		if status != "" && it.Status.Value != status {
			continue
		}
		m := pairedItemMap(it)
		if slices.Contains(conflicts, it.Ref.ID()) {
			m["ambiguous_id"] = true
		}
		items = append(items, m)
	}
	return items
}

// docResult is the full document result: existing top-level metadata plus
// {id, fd?, path, frontmatter, body, revision}.
func docResult(r *vault.Record) map[string]any {
	m := map[string]any{
		"id": r.ID, "path": r.Path, "frontmatter": r.Frontmatter,
		"body": r.Body, "revision": r.Revision,
		"title": r.String("title"), "status": r.String("status"), "tags": r.Frontmatter["tags"],
	}
	switch r.Kind {
	case vault.DocFD:
		m["priority"], m["author"], m["created"] = r.String("priority"), r.String("author"), r.String("created")
	case vault.DocSDD:
		m["fd"], m["agent"] = r.FD, r.String("agent")
	}
	return m
}

func listItem(r *vault.Record) map[string]any {
	m := map[string]any{
		"id": r.ID, "title": r.String("title"), "status": r.String("status"),
		"path": r.Path, "revision": r.Revision,
	}
	if r.Kind == vault.DocFD {
		m["priority"], m["author"] = r.String("priority"), r.String("author")
	} else {
		m["fd"] = r.FD
	}
	if r.Ambiguous {
		m["ambiguous_id"] = true
	}
	return m
}

func (p *VaultProvider) fdID(a args, key string) (string, error) {
	id, err := a.required(key)
	if err != nil {
		return "", err
	}
	return id, vault.ValidateID(vault.DocFD, id)
}

func (p *VaultProvider) sddID(a args, key string) (string, error) {
	id, err := a.required(key)
	if err != nil {
		return "", err
	}
	return id, vault.ValidateID(vault.DocSDD, id)
}

// --- get / list ---

func (p *VaultProvider) callFDGet(ctx context.Context, a args) (any, error) {
	if p.authoring() {
		if err := a.only("id"); err != nil {
			return nil, err
		}
	}
	id, err := p.fdID(a, "id")
	if err != nil {
		return nil, err
	}
	recs, err := vault.ListFDs(ctx, p.store)
	if err != nil {
		return nil, err
	}
	paired, err := vault.PairedFDIDs(ctx, p.store)
	if err != nil {
		return nil, err
	}
	if slices.Contains(paired, id) {
		if vault.IDOccupied(recs, id) {
			return nil, crossLayout(id)
		}
		return p.pairedDoc(ctx, contract.Ref{Kind: vault.DocFD, FD: id})
	}
	rec, err := vault.FindUnique(recs, vault.DocFD, id)
	if err != nil {
		return nil, p.archivedAbsent(ctx, vault.DocFD, "", id, err)
	}
	return docResult(rec), nil
}

func (p *VaultProvider) callFDList(ctx context.Context, a args) (any, error) {
	if p.authoring() {
		if err := a.only("status"); err != nil {
			return nil, err
		}
	}
	status, err := a.str("status")
	if err != nil {
		return nil, err
	}
	recs, err := vault.ListFDs(ctx, p.store)
	if err != nil {
		return nil, err
	}
	paired, err := p.pairedFDs(ctx, p.store)
	if err != nil {
		return nil, err
	}
	if len(paired) == 0 {
		return map[string]any{"count": countFiltered(recs, status), "fds": filtered(recs, status)}, nil
	}
	items := filteredWith(recs, paired, status)
	return map[string]any{"count": len(items), "fds": items}, nil
}

func filtered(recs []*vault.Record, status string) []map[string]any {
	items := []map[string]any{}
	for _, r := range recs {
		if status == "" || r.String("status") == status {
			items = append(items, listItem(r))
		}
	}
	return items
}

func countFiltered(recs []*vault.Record, status string) int { return len(filtered(recs, status)) }

func (p *VaultProvider) callSDDGet(ctx context.Context, a args) (any, error) {
	if p.authoring() {
		if err := a.only("fd", "id"); err != nil {
			return nil, err
		}
	}
	fd, err := p.fdID(a, "fd")
	if err != nil {
		return nil, err
	}
	id, err := p.sddID(a, "id")
	if err != nil {
		return nil, err
	}
	recs, err := vault.ListSDDs(ctx, p.store, fd, p.authoring())
	if err != nil {
		return nil, err
	}
	isPaired, err := p.pairedGuardReads(ctx, fd, len(recs))
	if err != nil {
		return nil, err
	}
	if isPaired {
		ids, err := vault.PairedSDDIDs(ctx, p.store, fd)
		if err != nil {
			return nil, err
		}
		if slices.Contains(ids, id) {
			return p.pairedDoc(ctx, contract.Ref{Kind: vault.DocSDD, FD: fd, SDD: id})
		}
	}
	rec, err := vault.FindUnique(recs, vault.DocSDD, id)
	if err != nil {
		return nil, p.archivedAbsent(ctx, vault.DocSDD, fd, id, err)
	}
	return docResult(rec), nil
}

// pairedGuardReads reports whether fd is a paired FD for a read of its SDDs;
// legacy SDD files under it, or a legacy FD of the same identity, conflict.
func (p *VaultProvider) pairedGuardReads(ctx context.Context, fd string, legacySDDs int) (bool, error) {
	ids, err := vault.PairedFDIDs(ctx, p.store)
	if err != nil {
		return false, err
	}
	if !slices.Contains(ids, fd) {
		return false, nil
	}
	if legacySDDs > 0 {
		return false, crossLayout(fd)
	}
	fds, err := vault.ListFDs(ctx, p.store)
	if err != nil {
		return false, err
	}
	if vault.IDOccupied(fds, fd) {
		return false, crossLayout(fd)
	}
	return true, nil
}

func (p *VaultProvider) callSDDList(ctx context.Context, a args) (any, error) {
	if p.authoring() {
		if err := a.only("fd", "status"); err != nil {
			return nil, err
		}
	}
	fd, err := p.fdID(a, "fd")
	if err != nil {
		return nil, err
	}
	status, err := a.str("status")
	if err != nil {
		return nil, err
	}
	recs, err := vault.ListSDDs(ctx, p.store, fd, p.authoring())
	if err != nil {
		return nil, err
	}
	isPaired, err := p.pairedGuardReads(ctx, fd, len(recs))
	if err != nil {
		return nil, err
	}
	if !isPaired {
		return map[string]any{"count": countFiltered(recs, status), "sdds": filtered(recs, status)}, nil
	}
	env, err := p.env()
	if err != nil {
		return nil, err
	}
	items, err := contract.ListSDDs(ctx, p.store, env, fd)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, it := range items {
		if status == "" || it.Status.Value == status {
			out = append(out, pairedItemMap(it))
		}
	}
	return map[string]any{"count": len(out), "sdds": out}, nil
}

// --- create ---

var authoringForbiddenCreate = []string{"status", "reviewed", "reviewer", "scope", "constraints", "acceptance_criteria"}

func (p *VaultProvider) rejectForbidden(a args) error {
	for _, k := range authoringForbiddenCreate {
		if a.has(k) {
			return invalid("argument %q is not accepted when authoring; Markdown body is the single content authority and review state changes only through a revision-guarded update", k)
		}
	}
	return nil
}

func (p *VaultProvider) bodyArg(a args, def string) (string, error) {
	if !a.has("body") {
		if p.authoring() {
			return "", invalid("body is required")
		}
		return def, nil
	}
	body, err := a.str("body")
	if err != nil {
		return "", err
	}
	return body, vault.ValidateBody(body)
}

func (p *VaultProvider) callFDCreate(ctx context.Context, a args) (any, error) {
	if p.authoring() {
		if err := p.rejectForbidden(a); err != nil {
			return nil, err
		}
		if err := a.only("title", "body", "id", "author", "priority", "tags", "upstream_issue"); err != nil {
			return nil, err
		}
	}
	title, _, err := a.line("title", 300, false)
	if err != nil {
		return nil, err
	}
	if title == "" {
		return nil, invalid("title is required")
	}
	author, hasAuthor, err := a.line("author", 300, true)
	if err != nil {
		return nil, err
	}
	priority, hasPriority, err := a.line("priority", 80, true)
	if err != nil {
		return nil, err
	}
	issue, hasIssue, err := a.line("upstream_issue", 500, true)
	if err != nil {
		return nil, err
	}
	status := "planned"
	if !p.authoring() && a.has("status") {
		if status, err = a.str("status"); err != nil {
			return nil, err
		}
		if !slices.Contains(fdStatuses, status) {
			return nil, invalid("invalid status %q", status)
		}
	}
	var tags []string
	if a.has("tags") {
		if tags, err = a.strs("tags"); err != nil {
			return nil, err
		}
	}
	explicit, err := a.str("id")
	if err != nil {
		return nil, err
	}
	if explicit != "" {
		if err := vault.ValidateID(vault.DocFD, explicit); err != nil {
			return nil, err
		}
	}

	var enrichment map[string]any
	if p.registry != nil {
		enrichment = p.enrichFDWithKG(ctx, title)
	}

	var rec *vault.Record
	err = p.store.WithLock(ctx, func(tx *vault.Tx) error {
		existing, err := vault.ListFDs(ctx, tx)
		if err != nil {
			return err
		}
		id := explicit
		if id == "" {
			id = vault.NewFDID(title, author)
		}
		pairedIDs, err := vault.PairedFDIDs(ctx, tx)
		if err != nil {
			return err
		}
		if vault.IDOccupiedAny(existing, pairedIDs, id) {
			return vault.Errorf(vault.CodeConflict, "FD %s already exists", id)
		}
		if _, _, ok, err := p.derived().Archived("fd:" + id); err != nil {
			return err
		} else if ok {
			return vault.Errorf(vault.CodeConflict, "FD %s already exists in the archive catalog", id)
		}
		body, err := p.bodyArg(a, fmt.Sprintf("# %s: %s\n", id, title))
		if err != nil {
			return err
		}
		kvs := []vault.KV{{Key: "id", Value: id}, {Key: "title", Value: title}, {Key: "status", Value: status}}
		if hasPriority {
			kvs = append(kvs, vault.KV{Key: "priority", Value: priority})
		}
		if hasAuthor {
			kvs = append(kvs, vault.KV{Key: "author", Value: author})
		}
		kvs = append(kvs, vault.KV{Key: "created", Value: p.now().Format("2006-01-02")}, vault.KV{Key: "reviewed", Value: false})
		if len(tags) > 0 {
			kvs = append(kvs, vault.KV{Key: "tags", Value: tags})
		}
		if hasIssue {
			kvs = append(kvs, vault.KV{Key: "upstream_issue", Value: issue})
		}
		data, err := vault.BuildDocument(kvs, body)
		if err != nil {
			return err
		}
		doc, err := tx.Create(ctx, vault.VaultDir+"/fd/"+id+".md", data)
		if err != nil {
			return err
		}
		rec, err = vault.ParseRecord(vault.DocFD, "", doc)
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "fd_create", "tool", "forgia_vault_fd_create", "path", rec.Path)
	res := docResult(rec)
	if enrichment != nil {
		res["enrichment"] = enrichment
	}
	return res, nil
}

func (p *VaultProvider) callSDDCreate(ctx context.Context, a args) (any, error) {
	if p.authoring() {
		if err := p.rejectForbidden(a); err != nil {
			return nil, err
		}
		if err := a.only("fd", "title", "body", "id", "tags"); err != nil {
			return nil, err
		}
	}
	fdID, err := p.fdID(a, "fd")
	if err != nil {
		return nil, err
	}
	title, _, err := a.line("title", 300, false)
	if err != nil {
		return nil, err
	}
	if title == "" {
		return nil, invalid("title is required")
	}
	var tags []string
	if a.has("tags") {
		if tags, err = a.strs("tags"); err != nil {
			return nil, err
		}
	}
	explicit, err := a.str("id")
	if err != nil {
		return nil, err
	}
	if explicit != "" {
		if err := vault.ValidateID(vault.DocSDD, explicit); err != nil {
			return nil, err
		}
	}
	legacy, err := p.legacySDDFields(a)
	if err != nil {
		return nil, err
	}
	if isPaired, err := p.pairedGuard(ctx, p.store, fdID); err != nil {
		return nil, err
	} else if isPaired {
		return nil, pairedRefusal(fdID, "legacy sdd_create cannot add an SDD to it", repairCreate)
	}

	var enrichment map[string]any
	if p.registry != nil {
		enrichment = p.enrichSDDWithKG(ctx, title)
	}

	var rec *vault.Record
	err = p.store.WithLock(ctx, func(tx *vault.Tx) error {
		fds, err := vault.ListFDs(ctx, tx)
		if err != nil {
			return err
		}
		parent, err := vault.FindUnique(fds, vault.DocFD, fdID)
		if err != nil {
			return err
		}
		if p.authoring() {
			reviewed, _ := parent.Frontmatter["reviewed"].(bool)
			if st := parent.String("status"); !reviewed || (st != "approved" && st != "in-progress") {
				return vault.Errorf(vault.CodeConflict, "parent FD %s must be reviewed and approved or in-progress before SDD creation", fdID)
			}
		}
		existing, err := vault.ListSDDs(ctx, tx, fdID, p.authoring())
		if err != nil {
			return err
		}
		pairedIDs, err := vault.PairedSDDIDs(ctx, tx, fdID)
		if err != nil {
			return err
		}
		id := explicit
		if id == "" {
			if id, err = p.nextFreeSDDID(fdID, vault.NextSDDIDAny(existing, pairedIDs)); err != nil {
				return err
			}
		}
		if vault.IDOccupiedAny(existing, pairedIDs, id) {
			return vault.Errorf(vault.CodeConflict, "SDD %s already exists under %s", id, fdID)
		}
		if _, _, ok, err := p.derived().Archived("sdd:" + fdID + "/" + id); err != nil {
			return err
		} else if ok {
			return vault.Errorf(vault.CodeConflict, "SDD %s already exists under %s in the archive catalog", id, fdID)
		}
		body, err := p.bodyArg(a, fmt.Sprintf("# %s: %s\n\n> Parent FD: [[%s]]\n", id, title, fdID))
		if err != nil {
			return err
		}
		kvs := []vault.KV{
			{Key: "id", Value: id}, {Key: "fd", Value: fdID}, {Key: "title", Value: title},
			{Key: "status", Value: "planned"}, {Key: "created", Value: p.now().Format("2006-01-02")},
		}
		if len(tags) > 0 {
			kvs = append(kvs, vault.KV{Key: "tags", Value: tags})
		}
		kvs = append(kvs, legacy...)
		data, err := vault.BuildDocument(kvs, body)
		if err != nil {
			return err
		}
		doc, err := tx.Create(ctx, fmt.Sprintf("%s/sdd/%s/%s.md", vault.VaultDir, fdID, id), data)
		if err != nil {
			return err
		}
		rec, err = vault.ParseRecord(vault.DocSDD, fdID, doc)
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "sdd_create", "tool", "forgia_vault_sdd_create", "path", rec.Path)
	res := docResult(rec)
	if enrichment != nil {
		res["enrichment"] = enrichment
	}
	return res, nil
}

// nextFreeSDDID skips identities that exist in the archive catalog, probing at
// most 1000 candidates before it gives up with a conflict.
func (p *VaultProvider) nextFreeSDDID(fd, id string) (string, error) {
	for i := 0; i < 1000; i++ {
		_, _, ok, err := p.derived().Archived("sdd:" + fd + "/" + id)
		if err != nil {
			return "", err
		}
		if !ok {
			return id, nil
		}
		var n int
		if _, err := fmt.Sscanf(id, "SDD-%d", &n); err != nil {
			return "", vault.Errorf(vault.CodeConflict, "no free SDD identifier under %s", fd)
		}
		id = fmt.Sprintf("SDD-%03d", n+1)
	}
	return "", vault.Errorf(vault.CodeConflict, "no free SDD identifier under %s after 1000 probes", fd)
}

// legacySDDFields carries the ordinary-mode scope/constraints/criteria
// arguments into frontmatter (rejected in authoring before this point).
func (p *VaultProvider) legacySDDFields(a args) ([]vault.KV, error) {
	if p.authoring() {
		return nil, nil
	}
	var kvs []vault.KV
	if a.has("scope") {
		scope, err := a.str("scope")
		if err != nil {
			return nil, err
		}
		kvs = append(kvs, vault.KV{Key: "scope", Value: scope})
	}
	if a.has("constraints") {
		cm, ok := a.m["constraints"].(map[string]any)
		if !ok {
			return nil, invalid("constraints must be an object")
		}
		c := map[string]any{}
		for _, k := range []string{"language", "framework"} {
			if v, ok := cm[k].(string); ok {
				c[k] = v
			}
		}
		kvs = append(kvs, vault.KV{Key: "constraints", Value: c})
	}
	if a.has("acceptance_criteria") {
		crit, err := a.strs("acceptance_criteria")
		if err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(crit))
		for _, c := range crit {
			items = append(items, map[string]any{"criterion": c, "met": false})
		}
		kvs = append(kvs, vault.KV{Key: "acceptance_criteria", Value: items})
	}
	return kvs, nil
}

// --- update ---

func (p *VaultProvider) callFDUpdate(ctx context.Context, a args) (any, error) {
	fields := []string{"status", "reviewed", "reviewer", "priority", "tags", "assignee", "upstream_issue"}
	if p.authoring() {
		if err := a.only(append([]string{"id", "expected_revision", "body"}, fields...)...); err != nil {
			return nil, err
		}
	}
	id, err := p.fdID(a, "id")
	if err != nil {
		return nil, err
	}
	if isPaired, err := p.pairedGuard(ctx, p.store, id); err != nil {
		return nil, err
	} else if isPaired {
		return nil, pairedRefusal(id, "legacy fd_update cannot modify it", repairUpdate)
	}
	set, err := p.metadataPatch(a, fields, fdStatuses)
	if err != nil {
		return nil, err
	}
	res, err := p.update(ctx, a, vault.DocFD, "", id, set)
	return res, p.archivedAbsent(ctx, vault.DocFD, "", id, err)
}

func (p *VaultProvider) callSDDUpdate(ctx context.Context, a args) (any, error) {
	fields := []string{"status", "agent", "assigned_to", "started", "completed", "tags"}
	if p.authoring() {
		if err := a.only(append([]string{"fd", "id", "expected_revision", "body"}, fields...)...); err != nil {
			return nil, err
		}
	}
	fd, err := p.fdID(a, "fd")
	if err != nil {
		return nil, err
	}
	id, err := p.sddID(a, "id")
	if err != nil {
		return nil, err
	}
	if isPaired, err := p.pairedGuard(ctx, p.store, fd); err != nil {
		return nil, err
	} else if isPaired {
		return nil, p.archivedPairedSDD(ctx, fd, id, pairedRefusal(fd, "legacy sdd_update cannot modify its SDDs", repairUpdate))
	}
	set, err := p.metadataPatch(a, fields, sddStatuses)
	if err != nil {
		return nil, err
	}
	res, err := p.update(ctx, a, vault.DocSDD, fd, id, set)
	return res, p.archivedAbsent(ctx, vault.DocSDD, fd, id, err)
}

func (p *VaultProvider) metadataPatch(a args, fields, statuses []string) ([]vault.KV, error) {
	var set []vault.KV
	for _, f := range fields {
		if !a.has(f) {
			continue
		}
		switch f {
		case "reviewed":
			b, err := a.boolean(f)
			if err != nil {
				return nil, err
			}
			set = append(set, vault.KV{Key: f, Value: b})
		case "tags":
			t, err := a.strs(f)
			if err != nil {
				return nil, err
			}
			set = append(set, vault.KV{Key: f, Value: t})
		case "status":
			s, err := a.str(f)
			if err != nil {
				return nil, err
			}
			if !slices.Contains(statuses, s) {
				return nil, invalid("invalid status %q", s)
			}
			set = append(set, vault.KV{Key: f, Value: s})
		default:
			s, _, err := a.line(f, 500, true)
			if err != nil {
				return nil, err
			}
			set = append(set, vault.KV{Key: f, Value: s})
		}
	}
	return set, nil
}

func (p *VaultProvider) update(ctx context.Context, a args, kind vault.DocKind, fd, id string, set []vault.KV) (any, error) {
	var body *string
	if a.has("body") {
		b, err := a.str("body")
		if err != nil {
			return nil, err
		}
		if err := vault.ValidateBody(b); err != nil {
			return nil, err
		}
		body = &b
	}
	if len(set) == 0 && body == nil {
		return nil, invalid("at least one field to update or a body is required")
	}
	expected, err := a.str("expected_revision")
	if err != nil {
		return nil, err
	}
	if expected == "" && (p.authoring() || body != nil) {
		return nil, invalid("expected_revision is required")
	}
	if expected != "" {
		if err := vault.ValidateRevision(expected); err != nil {
			return nil, err
		}
	}

	var rec *vault.Record
	err = p.store.WithLock(ctx, func(tx *vault.Tx) error {
		var recs []*vault.Record
		var err error
		if kind == vault.DocFD {
			recs, err = vault.ListFDs(ctx, tx)
		} else {
			recs, err = vault.ListSDDs(ctx, tx, fd, p.authoring())
		}
		if err != nil {
			return err
		}
		cur, err := vault.FindUnique(recs, kind, id)
		if err != nil {
			return err
		}
		if cur.Format != "md" {
			return vault.Errorf(vault.CodeUnsupportedFormat, "%s is not a Markdown document and cannot be modified", cur.Path)
		}
		if expected != "" && expected != cur.Revision {
			return vault.Errorf(vault.CodeConflict, "revision mismatch: current revision is %s", cur.Revision)
		}
		data, err := vault.PatchDocument(cur.Raw, set, body)
		if err != nil {
			return err
		}
		doc, err := tx.Replace(ctx, cur.Path, cur.Revision, data)
		if err != nil {
			return err
		}
		rec, err = vault.ParseRecord(kind, fd, doc)
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "vault update", "path", rec.Path)
	res := docResult(rec)
	if !p.authoring() {
		res["updated"] = true
	}
	return res, nil
}
