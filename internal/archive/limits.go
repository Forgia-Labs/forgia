package archive

import (
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Limits of the archive (decisions 1, 7 and 12).
const (
	MaxMembers     = 2000
	MaxMemberBytes = 32 << 20
	MaxTotalBytes  = 1 << 30
	MaxRatio       = 1000
	MaxItemFiles   = 2000
	MaxTxnItems    = 2000
	MaxLogicalPath = 240
	MaxMemberName  = 305
	MaxPackBytes   = MaxTotalBytes + 16<<20
	MaxDepth       = 8
	LockWait       = 15 * time.Second
)

// Limits are the lowerable limits. A zero field means the default.
type Limits struct {
	MaxMembers, MaxItemFiles, MaxTxnItems, MaxRatio int
	MaxMemberBytes, MaxTotalBytes                   int64
}

// DefaultLimits returns the package limits.
func DefaultLimits() Limits {
	return Limits{MaxMembers: MaxMembers, MaxItemFiles: MaxItemFiles, MaxTxnItems: MaxTxnItems, MaxRatio: MaxRatio,
		MaxMemberBytes: MaxMemberBytes, MaxTotalBytes: MaxTotalBytes}
}

// resolve fills zero fields with defaults and refuses a value above a default.
func (l Limits) resolve() (Limits, error) {
	d := DefaultLimits()
	out := d
	pick := func(name string, got, def int64, dst *int64) error {
		switch {
		case got == 0:
		case got < 0 || got > def:
			return invalid("limit %s must be between 1 and %d", name, def)
		default:
			*dst = got
		}
		return nil
	}
	var v [6]int64
	for i, x := range []struct {
		name     string
		got, def int64
	}{
		{"members", int64(l.MaxMembers), int64(d.MaxMembers)},
		{"item files", int64(l.MaxItemFiles), int64(d.MaxItemFiles)},
		{"transaction items", int64(l.MaxTxnItems), int64(d.MaxTxnItems)},
		{"ratio", int64(l.MaxRatio), int64(d.MaxRatio)},
		{"member bytes", l.MaxMemberBytes, d.MaxMemberBytes},
		{"total bytes", l.MaxTotalBytes, d.MaxTotalBytes},
	} {
		v[i] = x.def
		if err := pick(x.name, x.got, x.def, &v[i]); err != nil {
			return Limits{}, err
		}
	}
	out.MaxMembers, out.MaxItemFiles, out.MaxTxnItems, out.MaxRatio = int(v[0]), int(v[1]), int(v[2]), int(v[3])
	out.MaxMemberBytes, out.MaxTotalBytes = v[4], v[5]
	return out, nil
}

// EffectiveLimits returns the limits in force: the package default unless a
// test lowered one through Kit. An invalid (raised) value is ignored here and
// refused by every operation (invalid_input).
func (k Kit) EffectiveLimits() Limits {
	l, err := k.Limits.resolve()
	if err != nil {
		return DefaultLimits()
	}
	return l
}

func (k Kit) limits() (Limits, error) { return k.Limits.resolve() }

// maxStoredDoc is the size cap of every document of this package.
const maxStoredDoc = vault.MaxStoredDocumentBytes
