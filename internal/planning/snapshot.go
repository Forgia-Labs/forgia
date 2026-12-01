package planning

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Snapshot limits. A tree over either limit is not tracked.
const maxGateFileBytes = 1 << 20

// Variables only so tests can lower them.
var (
	maxSnapshotFiles = 20000
	maxSnapshotBytes = int64(256 << 20)
)

// Change kinds.
const (
	ChangeAdded    = "added"
	ChangeModified = "modified"
	ChangeDeleted  = "deleted"
	ChangeSymlink  = "symlink"
)

// WarnChangeDetectionSkipped is reported when a snapshot exceeded its limits.
const WarnChangeDetectionSkipped = "change detection skipped: limit"

// WarnGateFieldsNonReview flags gate-field edits by a method other than fd-review.
const WarnGateFieldsNonReview = "gate_fields_changed_by_non_review_method"

// WarnNoVaultChanges is reported when an authoring method completed but the
// vault is unchanged (typically the harness had no access to Forgia's MCP tools).
const WarnNoVaultChanges = "no_vault_changes: the harness reported completion but wrote nothing to the vault"

// authoringMethods are the methods expected to write to the vault (not fd-review).
var authoringMethods = map[string]bool{"arch-init": true, "arch-update": true, "fd-new": true, "fd-sdd": true}

// authoringLockPath is the FD-011 authoring store lock (internal/vault keeps
// its name unexported); it is an internal artifact, not an authored document.
const authoringLockPath = ".forgia/.authoring.lock"

// Change is one vault change.
type Change struct {
	Path     string `json:"path"`
	Change   string `json:"change"`
	Revision string `json:"revision,omitempty"`
}

type snapEntry struct {
	symlink bool
	target  string // symlink target
	sum     string // lowercase SHA-256 of a regular file
	gate    map[string]string
	isDoc   bool // FD/SDD Markdown file with parsed gate fields
}

type snapshot struct {
	entries map[string]snapEntry
	skipped bool
}

var gateFields = []string{"status", "reviewed", "reviewer"}

// takeSnapshot records the regular files under <root>/.forgia with SHA-256,
// without following symlinks (symlinks are recorded by target). A missing
// .forgia directory yields an empty snapshot.
func takeSnapshot(root string) (snapshot, error) {
	snap := snapshot{entries: map[string]snapEntry{}}
	r, err := os.OpenRoot(root)
	if err != nil {
		return snap, err
	}
	defer r.Close()
	fsys := r.FS()
	var files int
	var total int64
	var stop = fs.SkipAll
	err = fs.WalkDir(fsys, ".forgia", func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if path == ".forgia" && os.IsNotExist(werr) {
				return nil
			}
			return werr
		}
		if path == authoringLockPath {
			return nil
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, lerr := os.Readlink(filepath.Join(root, filepath.FromSlash(path)))
			if lerr != nil {
				return lerr
			}
			snap.entries[path] = snapEntry{symlink: true, target: target}
		case d.Type().IsRegular():
			files++
			if files > maxSnapshotFiles {
				snap.skipped = true
				return stop
			}
			// Check the size before reading so a huge file is never hashed.
			info, ierr := d.Info()
			if ierr != nil {
				return ierr
			}
			if total+info.Size() > maxSnapshotBytes {
				snap.skipped = true
				return stop
			}
			sum, size, data, herr := hashFile(fsys, path, wantsGate(path))
			if herr != nil {
				return herr
			}
			total += size
			if total > maxSnapshotBytes {
				snap.skipped = true
				return stop
			}
			e := snapEntry{sum: sum}
			if data != nil {
				e.isDoc, e.gate = true, parseGateFields(data)
			}
			snap.entries[path] = e
		}
		return nil
	})
	if err != nil {
		return snapshot{}, err
	}
	if snap.skipped {
		snap.entries = map[string]snapEntry{}
	}
	return snap, nil
}

func wantsGate(path string) bool {
	return strings.HasSuffix(path, ".md") &&
		(strings.HasPrefix(path, ".forgia/fd/") || strings.HasPrefix(path, ".forgia/sdd/"))
}

// hashFile hashes a regular file; with keep it also returns the content when
// it is small enough for frontmatter parsing.
func hashFile(fsys fs.FS, path string, keep bool) (sum string, size int64, data []byte, err error) {
	f, err := fsys.Open(path)
	if err != nil {
		return "", 0, nil, err
	}
	defer f.Close()
	h := sha256.New()
	var buf bytes.Buffer
	var w io.Writer = h
	if keep {
		w = io.MultiWriter(h, &limitedBuffer{buf: &buf, max: maxGateFileBytes})
	}
	size, err = io.Copy(w, f)
	if err != nil {
		return "", 0, nil, err
	}
	if keep && size <= maxGateFileBytes {
		data = buf.Bytes()
		if data == nil {
			data = []byte{}
		}
	}
	return hex.EncodeToString(h.Sum(nil)), size, data, nil
}

// limitedBuffer keeps at most max bytes.
type limitedBuffer struct {
	buf *bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.max - l.buf.Len(); room > 0 {
		if len(p) < room {
			room = len(p)
		}
		l.buf.Write(p[:room])
	}
	return len(p), nil
}

// parseGateFields reads the top-level status, reviewed and reviewer keys of a
// Markdown file's leading frontmatter block.
func parseGateFields(data []byte) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), maxGateFileBytes)
	if !sc.Scan() || strings.TrimRight(sc.Text(), " \t\r") != "---" {
		return out
	}
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimRight(line, " \t") == "---" {
			break
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(key, " ") || strings.HasPrefix(key, "\t") {
			continue
		}
		key = strings.TrimSpace(key)
		for _, g := range gateFields {
			if key == g {
				out[key] = unquoteScalar(val)
			}
		}
	}
	return out
}

func unquoteScalar(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.Index(v, " #"); i >= 0 && !strings.HasPrefix(v, `"`) && !strings.HasPrefix(v, "'") {
		v = strings.TrimSpace(v[:i])
	}
	if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
		v = v[1 : len(v)-1]
	}
	return v
}

// diffSnapshots lists added, modified, deleted and (new or retargeted)
// symlink entries sorted by path, and the gate-field warnings of changed FD
// and SDD documents.
func diffSnapshots(before, after snapshot, method string) ([]Change, []string) {
	var changes []Change
	var warnings []string
	var gateChanged bool
	for path, a := range after.entries {
		b, existed := before.entries[path]
		switch {
		case a.symlink:
			if !existed || !b.symlink || b.target != a.target {
				changes = append(changes, Change{Path: path, Change: ChangeSymlink})
			}
			continue
		case !existed || b.symlink:
			changes = append(changes, Change{Path: path, Change: ChangeAdded, Revision: a.sum})
		case b.sum != a.sum:
			changes = append(changes, Change{Path: path, Change: ChangeModified, Revision: a.sum})
		default:
			continue
		}
		if !a.isDoc {
			continue
		}
		var bg map[string]string
		if existed && !b.symlink {
			bg = b.gate
		}
		for _, f := range gateFieldDiffs(bg, a.gate, existed && !b.symlink) {
			warnings = append(warnings, "gate field changed: "+path+": "+f)
			gateChanged = true
		}
	}
	for path, b := range before.entries {
		if _, ok := after.entries[path]; !ok && !b.symlink {
			changes = append(changes, Change{Path: path, Change: ChangeDeleted})
		}
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	sort.Strings(warnings)
	if gateChanged && method != "fd-review" {
		warnings = append(warnings, WarnGateFieldsNonReview)
	}
	return changes, warnings
}

// gateFieldDiffs describes the changed gate fields of one document. For a new
// document the defaults of an unreviewed draft (status planned, reviewed false,
// no reviewer) are not changes; anything else is.
func gateFieldDiffs(before, after map[string]string, existed bool) []string {
	var out []string
	for _, f := range gateFields {
		b, a := before[f], after[f]
		if !existed {
			switch f {
			case "status":
				if a == "" || a == "planned" {
					continue
				}
			case "reviewed":
				if a == "" || a == "false" {
					continue
				}
			default:
				if a == "" {
					continue
				}
			}
		} else if a == b {
			continue
		}
		out = append(out, f+" "+quote(b)+" -> "+quote(a))
	}
	return out
}

func quote(s string) string { return `"` + s + `"` }
