package archive

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

var (
	revRE      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	txnRE      = regexp.MustCompile(`^tx-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{8}(-[0-9]{1,3})?$`)
	packNameRE = regexp.MustCompile(`^pack-[0-9]{8}-[0-9a-f]{8}$`)
)

// ValidTxn reports whether s is a transaction id.
func ValidTxn(s string) bool { return txnRE.MatchString(s) }

// ValidPackName reports whether s is a pack name.
func ValidPackName(s string) bool { return packNameRE.MatchString(s) }

func validRev(s string) bool { return revRE.MatchString(s) }

// Identity names an archive item: kind, ids and optionally a revision.
type Identity struct{ Kind, FD, ID, Revision string } // FD only for kind sdd

// ParseIdentity parses "fd:FD-3fa2", "sdd:FD-3fa2/SDD-001@<rev>" and
// "legacy-fd:FD-0007@<rev>".
func ParseIdentity(s string) (Identity, error) {
	var id Identity
	kind, rest, ok := strings.Cut(s, ":")
	if !ok {
		return id, invalid("identity %q has no kind prefix (fd:, sdd: or legacy-fd:)", s)
	}
	if strings.Count(rest, "@") > 1 {
		return id, invalid("identity has more than one '@'")
	}
	rest, rev, hasRev := strings.Cut(rest, "@")
	if hasRev {
		if !validRev(rev) {
			return id, invalid("identity revision must be 64 lowercase hex characters")
		}
		id.Revision = rev
	}
	switch kind {
	case KindFD, KindLegacyFD:
		if err := vault.ValidateID(vault.DocFD, rest); err != nil {
			return Identity{}, invalid("identity names an invalid FD id")
		}
		id.Kind, id.ID = kind, rest
	case KindSDD:
		fd, sdd, ok := strings.Cut(rest, "/")
		if !ok {
			return Identity{}, invalid("an sdd identity is sdd:<FD>/<SDD>")
		}
		if vault.ValidateID(vault.DocFD, fd) != nil {
			return Identity{}, invalid("identity names an invalid FD id")
		}
		if vault.ValidateID(vault.DocSDD, sdd) != nil {
			return Identity{}, invalid("identity names an invalid SDD id")
		}
		id.Kind, id.FD, id.ID = kind, fd, sdd
	default:
		return Identity{}, invalid("unknown identity kind %q", kind)
	}
	return id, nil
}

// Base returns the identity without @revision.
func (i Identity) Base() string {
	if i.Kind == KindSDD {
		return KindSDD + ":" + i.FD + "/" + i.ID
	}
	return i.Kind + ":" + i.ID
}

// String renders the identity, with @revision when set.
func (i Identity) String() string {
	if i.Revision == "" {
		return i.Base()
	}
	return i.Base() + "@" + i.Revision
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }
