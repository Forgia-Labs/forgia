package planning

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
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
	meta    bool   // metadata-only entry (see isMetadataOnly): size and mtime, never opened
	size    int64  // size of a metadata-only entry
	mtime   int64  // ModTime().UnixNano() of a metadata-only entry
	gate    map[string]string
	isDoc   bool // FD/SDD Markdown file with parsed gate fields

	// lifecycle.json below .forgia/fd (retained for the paired gate).
	isLifecycle bool
	lcParsed    bool   // size within the bound and valid JSON with a status
	lcStatus    string // stored status when parsed
	lcFirst     bool   // status planned with exactly one history entry null -> planned
}

type snapshot struct {
	entries map[string]snapEntry
	skipped bool
}

var gateFields = []string{"status", "reviewed", "reviewer"}

// takeSnapshot records the regular files under <root>/.forgia with SHA-256,
// without following symlinks (symlinks are recorded by target). A missing
// .forgia directory yields an empty snapshot. managed is the vault kind that
// the composition resolved before the launch; the snapshots before and after
// the harness get the same value (see isMetadataOnly).
func takeSnapshot(root string, managed bool) (snapshot, error) {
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
			if isMetadataOnly(path, managed) {
				// Archive packs and transaction leftovers, and in a managed
				// vault the steering tree and a leftover Dev Guide: path, size
				// and mtime only. The file is never opened and does not count
				// toward the byte budget (it still counts toward the file limit
				// above).
				snap.entries[path] = snapEntry{meta: true, size: info.Size(), mtime: info.ModTime().UnixNano()}
				return nil
			}
			if total+info.Size() > maxSnapshotBytes {
				snap.skipped = true
				return stop
			}
			isLC := isLifecyclePath(path)
			sum, size, data, herr := hashFile(fsys, path, wantsGate(path) || isLC)
			if herr != nil {
				return herr
			}
			total += size
			if total > maxSnapshotBytes {
				snap.skipped = true
				return stop
			}
			e := snapEntry{sum: sum}
			switch {
			case isLC:
				e.isLifecycle = true
				e.lcParsed, e.lcStatus, e.lcFirst = parseLifecycle(data)
			case data != nil:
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

// Metadata-only archive trees (FD-012 "Planning snapshots"): packs and their
// indexes, retired and quarantined packs and the transaction temp directories.
// The journal, catalog, releases and the archive lock are hashed like any other
// file. A same-size, same-mtime rewrite of a pack is not detected; packs are
// verified by their indexes (forgia archive verify), not by planning runs.
var metadataOnlyPrefixes = []string{
	".forgia/archive/packs/", ".forgia/archive/retired/", ".forgia/archive/quarantine/", ".forgia/archive/tmp/",
}

// managedMetadataOnlyPrefixes are metadata-only in a managed vault (FD-017):
// the installed steering packages and a leftover Dev Guide. The resolver has
// verified every indexed guide during composition; the snapshots do not open
// a guide or a Dev Guide file again. An added, removed, resized or re-timed
// file is still reported; a same-size, same-mtime rewrite is not, and the
// resolver refuses such a guide at the next run. .forgia/steering.toml is
// outside these trees and is hashed.
var managedMetadataOnlyPrefixes = []string{".forgia/steering/", devGuideDir + "/"}

func isMetadataOnly(path string, managed bool) bool {
	if managed {
		for _, p := range managedMetadataOnlyPrefixes {
			if strings.HasPrefix(path, p) {
				return true
			}
		}
	}
	for _, p := range metadataOnlyPrefixes {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

// wantsGate selects the legacy frontmatter gate: Markdown below .forgia/fd or
// .forgia/sdd, except inside a paired folder (a contract pair, judged by the
// paired rule instead).
func wantsGate(path string) bool {
	if _, inPaired := classifyPaired(path); inPaired {
		return false
	}
	return strings.HasSuffix(path, ".md") &&
		(strings.HasPrefix(path, ".forgia/fd/") || strings.HasPrefix(path, ".forgia/sdd/"))
}

var (
	pairedFDName  = regexp.MustCompile(`^FD-[A-Za-z0-9]{1,10}$`)
	pairedSDDName = regexp.MustCompile(`^SDD-[A-Za-z0-9]{1,10}$`)
)

// isLifecyclePath reports a lifecycle.json anywhere below .forgia/fd (retained
// by the snapshot; only the anchored locations are gated).
func isLifecyclePath(path string) bool {
	return strings.HasPrefix(path, ".forgia/fd/") && strings.HasSuffix(path, "/lifecycle.json")
}

// Roles of a path inside a paired folder.
const (
	roleLifecycle = "lifecycle"
	roleRecord    = "record"
	roleContract  = "contract"
)

// pairedClass describes a path inside a paired folder: the folder of its pair
// (.forgia/fd/<FD> or .forgia/fd/<FD>/sdd/<SDD>), the pair identifier, whether
// it is an SDD pair and the role of the file ("" for files that are never
// gated: WORKLOG.md, pending files, anything else).
type pairedClass struct {
	folder, id string
	sdd        bool
	role       string
}

// classifyPaired classifies a project-relative path. inPaired is true for every
// path below .forgia/fd/<FD>/ whose directory name is a valid FD identifier (a
// legacy FD is a file directly under fd/ and keeps the legacy rule).
func classifyPaired(path string) (c pairedClass, inPaired bool) {
	parts := strings.Split(path, "/")
	if len(parts) < 4 || parts[0] != ".forgia" || parts[1] != "fd" || !pairedFDName.MatchString(parts[2]) {
		return c, false
	}
	fd := parts[2]
	if len(parts) == 4 {
		c = pairedClass{folder: ".forgia/fd/" + fd, id: fd}
		switch parts[3] {
		case "lifecycle.json":
			c.role = roleLifecycle
		case fd + ".json", fd + ".md":
			c.role = roleContract
		}
		return c, true
	}
	if parts[3] != "sdd" || len(parts) < 6 || !pairedSDDName.MatchString(parts[4]) {
		return pairedClass{}, true
	}
	sdd := parts[4]
	c = pairedClass{folder: strings.Join(parts[:5], "/"), id: sdd, sdd: true}
	rest := parts[5:]
	switch {
	case len(rest) == 1 && rest[0] == "lifecycle.json":
		c.role = roleLifecycle
	case len(rest) == 1 && (rest[0] == sdd+".json" || rest[0] == sdd+".md"):
		c.role = roleContract
	case len(rest) == 1 && rest[0] == "finalization.json":
		c.role = roleRecord
	case rest[0] == "attempts" && len(rest) >= 2:
		c.role = roleRecord
	}
	return c, true
}

// lifecycleDoc is the part of lifecycle.json the gate reads.
type lifecycleDoc struct {
	Status  *string `json:"status"`
	History []struct {
		From *string `json:"from"`
		To   *string `json:"to"`
	} `json:"history"`
}

// parseLifecycle reads status and history from the retained content. data is
// nil when the file exceeded the bound; anything that is not valid JSON with a
// status is unparsable.
func parseLifecycle(data []byte) (parsed bool, status string, first bool) {
	if data == nil {
		return false, "", false
	}
	var d lifecycleDoc
	if err := json.Unmarshal(data, &d); err != nil || d.Status == nil {
		return false, "", false
	}
	first = *d.Status == "planned" && len(d.History) == 1 && d.History[0].From == nil &&
		d.History[0].To != nil && *d.History[0].To == "planned"
	return true, *d.Status, first
}

// lcGates reports that a lifecycle entry of the folder makes its contract files
// gated: unparsable, a symlink, or the status that binds an approval (approved
// for an FD folder, ready for an SDD folder).
func lcGates(e snapEntry, present, sdd bool) bool {
	if !present {
		return false
	}
	if e.symlink || !e.lcParsed {
		return true
	}
	if sdd {
		return e.lcStatus == "ready"
	}
	return e.lcStatus == "approved"
}

// pairedGate decides whether one recorded change inside a paired folder is a
// gate change and returns its warning line. Folders are judged one by one: an
// SDD pair added under an approved FD never gates the FD folder.
func pairedGate(path, change string, before, after snapshot) (string, bool) {
	c, in := classifyPaired(path)
	if !in || c.role == "" {
		return "", false
	}
	line := "gate change: " + path + ": " + c.role + " " + change
	_, jsonBefore := before.entries[c.folder+"/"+c.id+".json"]
	_, jsonAfter := after.entries[c.folder+"/"+c.id+".json"]
	lcPath := c.folder + "/lifecycle.json"
	lcB, okB := before.entries[lcPath]
	lcA, okA := after.entries[lcPath]
	switch c.role {
	case roleRecord:
		return line, true
	case roleLifecycle:
		// The only free lifecycle is the planned, single-entry one written
		// together with a new pair (contract_create in this run).
		a, existedBefore := after.entries[path], okB
		if change == ChangeAdded && !existedBefore && okA && a.lcParsed && a.lcFirst && !a.symlink && !jsonBefore && jsonAfter {
			return "", false
		}
		return line, true
	default: // roleContract
		if !jsonBefore && jsonAfter && !okB {
			return "", false // the pair is created in this run
		}
		if lcGates(lcB, okB, c.sdd) || lcGates(lcA, okA, c.sdd) || ((!okB || !okA) && jsonBefore) {
			return line, true
		}
		return "", false
	}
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
		case b.sum != a.sum || b.meta != a.meta || b.size != a.size || b.mtime != a.mtime:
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
	// Paired folders: lifecycle, records and the contract files of an approved
	// FD or a ready SDD. No method may write a lifecycle (authoring has no
	// lifecycle_set), so the flag also applies to fd-review.
	pairedGated := false
	for _, c := range changes {
		if line, ok := pairedGate(c.Path, c.Change, before, after); ok {
			warnings = append(warnings, line)
			pairedGated = true
		}
	}
	sort.Strings(warnings)
	if (gateChanged && method != "fd-review") || pairedGated {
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
