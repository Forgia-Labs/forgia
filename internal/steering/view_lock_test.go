package steering

import (
	"context"
	"testing"
	"time"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

func TestSteeringViewInsideVaultLock(t *testing.T) {
	store, _ := active(t)
	install(t, store, next(t, "1.1.0", docChecklist))
	upgrade(t, store, "1.1.0")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var view contract.SteeringView = View{}
	err := store.WithLock(ctx, func(tx *vault.Tx) error {
		resolved, err := view.Resolved(ctx, tx.Store)
		if err != nil {
			return err
		}
		if len(resolved.Packages) != 1 || resolved.Packages[0].Version != "1.1.0" {
			t.Fatalf("unexpected selection: %+v", resolved.Packages)
		}
		oldPath := fxDir + "/guides/cad/review-checklist.md"
		old, ok, err := view.Installed(ctx, tx.Store, oldPath)
		if err != nil {
			return err
		}
		if !ok || old.Version != "1.0.0" || old.Path != oldPath {
			t.Fatalf("unexpected historical guide: %+v", old)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
