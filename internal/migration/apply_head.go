package migration

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/forgia-labs/forgia/internal/vault"
)

// headReader lists and hashes the tree whose source head is computed: the
// store for .forgia, or the view on the backup forgia/ of a migrated vault,
// which presents that directory under the paths it had as .forgia and applies
// its own deny policy to them.
type headReader interface {
	ReadDir(ctx context.Context, rel string) ([]vault.DirEntry, error)
	HashFile(ctx context.Context, rel string, max int64) (vault.StreamResult, error)
}

// tree returns the reader of the walk of the head.
func (b *builder) tree() headReader {
	if b.reader != nil {
		return b.reader
	}
	return b.s
}

// backupHead computes the source head of the backup forgia/ of the project
// bound to s, by the rules of SourceHead: the same listing, the same four
// paths outside the head, and the deny policy of the backup itself. It is the
// one read that `forgia migration apply` makes below forgia/, which the store
// refuses to every other caller.
func backupHead(ctx context.Context, s *vault.Store) (string, error) {
	view := s.MigrationBackupView()
	if _, err := view.Policy(); err != nil {
		return "", err
	}
	b := &builder{ctx: ctx, s: s, reader: view}
	if err := b.list(); err != nil {
		return "", err
	}
	if len(b.listFailed) > 0 {
		return "", b.listFailed[0].err
	}
	return headDigest(b.inv.entries)
}

// jsonMap returns v as a member map, with numbers kept exact.
func jsonMap(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}
