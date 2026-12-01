package planning

import (
	"fmt"

	"github.com/forgia-labs/forgia/internal/vault"
)

func revisionOf(b []byte) string { return vault.Revision(b) }

func fmtSscan(s string, a ...any) (int, error) { return fmt.Sscan(s, a...) }
