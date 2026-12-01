package mcp

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/forgia-labs/forgia/internal/vault"
)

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
	rec, err := vault.FindUnique(recs, vault.DocFD, id)
	if err != nil {
		return nil, err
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
	return map[string]any{"count": countFiltered(recs, status), "fds": filtered(recs, status)}, nil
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
	rec, err := vault.FindUnique(recs, vault.DocSDD, id)
	if err != nil {
		return nil, err
	}
	return docResult(rec), nil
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
	return map[string]any{"count": countFiltered(recs, status), "sdds": filtered(recs, status)}, nil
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
		if vault.IDOccupied(existing, id) {
			return vault.Errorf(vault.CodeConflict, "FD %s already exists", id)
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
		id := explicit
		if id == "" {
			id = vault.NextSDDID(existing)
		}
		if vault.IDOccupied(existing, id) {
			return vault.Errorf(vault.CodeConflict, "SDD %s already exists under %s", id, fdID)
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
	set, err := p.metadataPatch(a, fields, fdStatuses)
	if err != nil {
		return nil, err
	}
	return p.update(ctx, a, vault.DocFD, "", id, set)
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
	set, err := p.metadataPatch(a, fields, sddStatuses)
	if err != nil {
		return nil, err
	}
	return p.update(ctx, a, vault.DocSDD, fd, id, set)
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
