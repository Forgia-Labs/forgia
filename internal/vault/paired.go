package vault

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// LayoutPaired marks an item stored as a contract pair (a folder per feature).
// Legacy items carry no layout.
const LayoutPaired = "paired"

// PairedSource lists the paired features of a project. It is implemented by
// internal/contract, which this package never imports.
type PairedSource interface {
	PairedFDs(ctx context.Context) ([]*FD, error)              // sorted by ID, paired layout
	PairedSDDs(ctx context.Context, fd string) ([]*SDD, error) // sorted by ID
}

// pairedNames returns the sorted names of the directories of dir whose name is
// a valid id of kind. A symlink or other entry with such a name is a conflict;
// other names (including files) are ignored. A missing dir has no names.
func pairedNames(ctx context.Context, r Reader, dir string, kind DocKind) ([]string, error) {
	entries, err := r.ReadDir(ctx, dir)
	if err != nil {
		if IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if ValidateID(kind, e.Name) != nil {
			continue
		}
		if e.Kind != KindDir {
			return nil, newError(CodeConflict, nil, "%s/%s is not a directory but its name is a %s identifier", dir, e.Name, strings.ToUpper(string(kind)))
		}
		out = append(out, e.Name)
	}
	sort.Strings(out)
	return out, nil
}

// PairedFDIDs lists the directories .forgia/fd/FD-*.
func PairedFDIDs(ctx context.Context, r Reader) ([]string, error) {
	return pairedNames(ctx, r, VaultDir+"/fd", DocFD)
}

// PairedSDDIDs lists the directories .forgia/fd/<fd>/sdd/SDD-*.
func PairedSDDIDs(ctx context.Context, r Reader, fd string) ([]string, error) {
	if err := ValidateID(DocFD, fd); err != nil {
		return nil, err
	}
	return pairedNames(ctx, r, VaultDir+"/fd/"+fd+"/sdd", DocSDD)
}

func pairedOccupies(paired []string, id string) bool {
	for _, stem := range paired {
		if stem == id || strings.HasPrefix(stem, id+"-") {
			return true
		}
	}
	return false
}

// IDOccupiedAny is IDOccupied extended to paired folder names.
func IDOccupiedAny(recs []*Record, paired []string, id string) bool {
	return IDOccupied(recs, id) || pairedOccupies(paired, id)
}

// NextSDDIDAny is NextSDDID extended to paired folder names.
func NextSDDIDAny(recs []*Record, paired []string) string {
	max := 0
	for _, s := range paired {
		if m := sddNumber.FindStringSubmatch(s); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > max {
				max = n
			}
		}
	}
	legacy := NextSDDID(recs)
	if n, err := strconv.Atoi(strings.TrimPrefix(legacy, "SDD-")); err == nil && n-1 > max {
		max = n - 1
	}
	return fmt.Sprintf("SDD-%03d", max+1)
}

// PairedConflicts returns the sorted identifiers present in both layouts.
func PairedConflicts(recs []*Record, paired []string) []string {
	var out []string
	for _, p := range paired {
		if IDOccupied(recs, p) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// pairedFolderExists reports whether the entry below the .forgia directory
// exists (any entry kind: the name is reserved).
func pairedFolderExists(forgiaDir string, parts ...string) bool {
	for _, p := range parts {
		if p == "" || strings.ContainsAny(p, "/\\") || p == ".." {
			return false
		}
	}
	_, err := os.Lstat(filepath.Join(append([]string{forgiaDir}, parts...)...))
	return err == nil
}

// IsPairedPath reports whether p (absolute or project-relative, either
// separator) names a file inside a paired folder: .forgia/fd/<FD>/... with a
// valid FD identifier directory, i.e. one or more components below it.
func IsPairedPath(p string) bool {
	segs := strings.Split(strings.ReplaceAll(p, "\\", "/"), "/")
	for i := 0; i+2 < len(segs); i++ {
		if segs[i] == "fd" && ValidateID(DocFD, segs[i+1]) == nil {
			if i > 0 && segs[i-1] == ".forgia" || i == 0 {
				return true
			}
		}
	}
	return false
}

// LayoutOf returns LayoutPaired for an FD or SDD whose file is in a paired
// folder, else "".
func LayoutOf(filePath string) string {
	if IsPairedPath(filePath) {
		return LayoutPaired
	}
	return ""
}

// PairedPathIDs extracts the FD (and SDD when present) identifiers of a path
// inside a paired folder: .forgia/fd/<FD>[/sdd/<SDD>]/...
func PairedPathIDs(p string) (fd, sdd string, ok bool) {
	segs := strings.Split(path.Clean(strings.ReplaceAll(p, "\\", "/")), "/")
	for i := 0; i+2 < len(segs); i++ {
		if segs[i] != "fd" || ValidateID(DocFD, segs[i+1]) != nil || (i > 0 && segs[i-1] != ".forgia") {
			continue
		}
		fd = segs[i+1]
		if i+4 < len(segs) && segs[i+2] == "sdd" && ValidateID(DocSDD, segs[i+3]) == nil {
			return fd, segs[i+3], true
		}
		return fd, "", true
	}
	return "", "", false
}
