package migration

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// The four paths outside the source head. The two lock files are created by
// any writer, and logs/ and run/ change during ordinary work; a directory
// named logs or run at any other depth is inside the head.
var outsideHead = map[string]bool{
	vault.VaultDir + "/.authoring.lock":       true,
	vault.VaultDir + "/archive/.archive.lock": true,
	vault.VaultDir + "/logs":                  true,
	vault.VaultDir + "/run":                   true,
}

// lockFiles are the two lock files: Forgia's own artifacts, which a migration
// itself creates. They are outside the head and outside the count of the
// anchored-pattern gate.
var lockFiles = map[string]bool{
	vault.VaultDir + "/.authoring.lock":       true,
	vault.VaultDir + "/archive/.archive.lock": true,
}

// runtimeDirs are the two directories outside the head. Their entries are in
// no list of the plan, but they exist in the original tree, so the
// anchored-pattern gate counts them, by name, when a pattern can reach them.
var runtimeDirs = []string{vault.VaultDir + "/logs", vault.VaultDir + "/run"}

// entry is one entry of the original vault. A path that the policy denies is
// listed by path and kind and is never read: it has no size and no digest.
type entry struct {
	Path   string
	Kind   vault.EntryKind
	Size   int64
	SHA256 string
	// Denied: the read policy denies the path. Unreadable: the store cannot
	// address or read it as a regular file (a name it refuses, a symbolic
	// link, a device).
	Denied, Unreadable bool
	// Outside: one of the four paths outside the head.
	Outside bool
}

func (e *entry) leaf() bool { return e.Kind != vault.KindDir }

// readable reports a regular file whose bytes the plan may read.
func (e *entry) readable() bool {
	return e.Kind == vault.KindFile && !e.Denied && !e.Unreadable
}

// listFailure is a directory of the head that the file system refused to
// list, with the failure of the store.
type listFailure struct {
	path string
	err  error
}

// inventory is every entry below .forgia, sorted by path.
type inventory struct {
	entries []*entry
	byPath  map[string]*entry
}

func (inv *inventory) get(p string) *entry { return inv.byPath[p] }

// under returns the entries strictly below dir, in path order.
func (inv *inventory) under(dir string) []*entry {
	var out []*entry
	prefix := dir + "/"
	for _, e := range inv.entries {
		if strings.HasPrefix(e.Path, prefix) {
			out = append(out, e)
		}
	}
	return out
}

// children returns the entries directly inside dir, in name order.
func (inv *inventory) children(dir string) []*entry {
	var out []*entry
	prefix := dir + "/"
	for _, e := range inv.entries {
		if strings.HasPrefix(e.Path, prefix) && !strings.Contains(e.Path[len(prefix):], "/") {
			out = append(out, e)
		}
	}
	return out
}

func baseName(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

func parentDir(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

// inventory lists the original vault through the store and computes the
// source head. Then it prepares the anchored-pattern gate: the patterns, the
// directories of the head that could not be listed, and the names of the
// entries below logs/ and run/, which are outside the head.
func (b *builder) inventory() error {
	if err := b.list(); err != nil {
		return err
	}
	head, err := headDigest(b.inv.entries)
	if err != nil {
		return err
	}
	b.plan.SourceHead = head
	if err := b.loadGate(); err != nil {
		return err
	}
	// A directory of the head that the file system refuses to list stops the
	// plan with the I/O failure of the store, unless a blocking read pattern
	// can match below it: then the finding is the incomplete count of that
	// pattern, and the plan is printed with enable false.
	for _, f := range b.listFailed {
		if !b.blockedBelow(f.path) {
			return f.err
		}
	}
	b.runtime, b.unlistable = nil, nil
	for _, e := range b.inv.entries {
		if e.Kind == vault.KindDir && !e.Outside && (e.Denied || e.Unreadable) {
			// Listed by path and kind only: nothing is known about what it holds.
			b.unlistable = append(b.unlistable, e.Path)
		}
	}
	return b.runtimeNames()
}

// runtimeNames takes the names of the entries below logs/ and run/ for the
// anchored-pattern gate. A branch is listed only when at least one anchored
// pattern can reach it (gatePattern.reaches). With the stock policy no pattern
// does, so nothing below the two directories is touched, and a directory
// there that cannot be listed changes nothing in the plan.
func (b *builder) runtimeNames() error {
	var dirs []string
	for _, dir := range runtimeDirs {
		if e := b.inv.get(dir); e == nil || e.Kind != vault.KindDir {
			continue // absent, or an entry that is not a directory: nothing below it
		}
		if b.reached(dir) {
			dirs = append(dirs, dir)
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	vaultDir, err := openVaultDir(b.s.RootPath())
	if err != nil {
		b.unlistable = append(b.unlistable, dirs...)
		return nil
	}
	defer vaultDir.Close()
	for _, dir := range dirs {
		if err := b.namesBelow(vaultDir, dir); err != nil {
			return err
		}
	}
	return nil
}

// openVaultDir returns a handle on the vault directory of the project,
// reached from a handle on the project root.
func openVaultDir(rootPath string) (*os.Root, error) {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return openDir(root, vault.VaultDir)
}

// errNotThisDirectory reports an entry that is not, or is no longer, the
// directory that its parent listed.
var errNotThisDirectory = errors.New("not a directory, or replaced while it was opened")

// openDir opens the directory name, one path component, inside the directory
// that parent is bound to, and returns a handle bound to it. Every step is
// relative to an open directory handle, never to a path name of the project:
// the entry is inspected without following it, opened through the same
// handle, and the opened directory must be the inspected one. A symbolic link
// has another identity than its target, so it is never followed, and an entry
// replaced between the two calls is refused. Only an entry that was seen as a
// directory is opened.
func openDir(parent *os.Root, name string) (*os.Root, error) {
	seen, err := parent.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !seen.IsDir() {
		return nil, errNotThisDirectory
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := dir.Stat(".")
	if err != nil || !os.SameFile(seen, opened) {
		_ = dir.Close()
		return nil, errNotThisDirectory
	}
	return dir, nil
}

// namesBelow adds the project path of every entry below dir to b.runtime. It
// is a names-only listing through a handle on the parent directory (openDir):
// a directory is listed, a symbolic link is never followed, and no file is
// opened, read or hashed. It does not go through the read policy of the
// store, which would refuse to list a denied directory: the gate has to count
// exactly the entries that a deny pattern names, and a name is all it takes
// from them. A sub-directory is entered only when a pattern can reach it.
//
// A directory that cannot be listed (no permission, removed or replaced since
// its parent was listed) is not an error of the plan: it is recorded in
// b.unlistable, and every pattern that can reach it gets an incomplete count.
func (b *builder) namesBelow(parent *os.Root, dir string) error {
	if err := b.ctx.Err(); err != nil {
		return err
	}
	b.trace("names", dir)
	handle, err := openDir(parent, baseName(dir))
	if err != nil {
		b.unlistable = append(b.unlistable, dir)
		return nil
	}
	defer handle.Close()
	entries, err := fs.ReadDir(handle.FS(), ".")
	if err != nil {
		// The names that were read still count; the count is incomplete.
		b.unlistable = append(b.unlistable, dir)
	}
	for _, de := range entries {
		p := dir + "/" + de.Name()
		b.runtime = append(b.runtime, p)
		if de.Type().IsDir() && b.reached(p) {
			if err := b.namesBelow(handle, p); err != nil {
				return err
			}
		}
	}
	return nil
}

// list walks the vault and sorts the entries by path.
func (b *builder) list() error {
	b.inv = &inventory{byPath: map[string]*entry{}}
	b.listFailed = nil
	if err := b.walk(vault.VaultDir); err != nil {
		return err
	}
	sort.Slice(b.inv.entries, func(i, j int) bool { return b.inv.entries[i].Path < b.inv.entries[j].Path })
	return nil
}

// softFailure reports an error that concerns one entry and not the run: the
// policy denies it, or the store refuses to address it. Cancellation and I/O
// failures stop the plan.
func softFailure(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	switch vault.CodeOf(err) {
	case vault.CodePolicyDenied, vault.CodeInvalidInput, vault.CodeConflict, vault.CodeUnsupportedFormat:
		return true
	}
	return false
}

// walk lists dir and everything below it. The four paths outside the head
// are recorded by name and kind only: such a file is not hashed and such a
// directory is not listed.
func (b *builder) walk(dir string) error {
	b.trace("readdir", dir)
	entries, err := b.tree().ReadDir(b.ctx, dir)
	if err != nil {
		e := b.inv.get(dir)
		if !softFailure(err) {
			if e == nil || !errors.Is(err, fs.ErrPermission) {
				return err
			}
			// The file system refuses to list a directory of the head. The
			// failure is kept: the caller decides whether it stops the run.
			e.Unreadable = true
			b.listFailed = append(b.listFailed, listFailure{path: dir, err: err})
			return nil
		}
		if e == nil {
			// The vault directory itself cannot be listed.
			e = &entry{Path: dir, Kind: vault.KindDir}
			b.inv.entries = append(b.inv.entries, e)
			b.inv.byPath[dir] = e
		}
		if vault.CodeOf(err) == vault.CodePolicyDenied {
			e.Denied = true
		} else {
			e.Unreadable = true
		}
		return nil
	}
	for _, de := range entries {
		p := dir + "/" + de.Name
		e := &entry{Path: p, Kind: de.Kind, Outside: outsideHead[p]}
		b.inv.entries = append(b.inv.entries, e)
		b.inv.byPath[p] = e
		switch de.Kind {
		case vault.KindDir:
			if e.Outside {
				continue
			}
			if err := b.walk(p); err != nil {
				return err
			}
		case vault.KindFile:
			if e.Outside {
				continue
			}
			res, err := b.tree().HashFile(b.ctx, p, math.MaxInt64)
			if err != nil {
				if !softFailure(err) {
					return err
				}
				// The store refused before opening the file.
				b.trace("refused", p)
				if vault.CodeOf(err) == vault.CodePolicyDenied {
					e.Denied = true
				} else {
					e.Unreadable = true
				}
				continue
			}
			b.trace("hash", p)
			e.Size, e.SHA256 = res.Size, res.SHA256
		default:
			e.Unreadable = true // a symbolic link or another entry kind is never followed or opened
		}
	}
	return nil
}

// headDigest is the SHA-256 of the canonical listing of the entries inside
// the head: path and kind for every entry, size and SHA-256 for a regular
// file that was read, and the flag "denied" or "unreadable" otherwise.
func headDigest(entries []*entry) (string, error) {
	list := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		if e.Outside {
			continue
		}
		m := map[string]any{"path": e.Path, "kind": string(e.Kind)}
		switch {
		case e.Denied:
			m["denied"] = true
		case e.Unreadable && (e.Kind == vault.KindFile || e.Kind == vault.KindDir):
			m["unreadable"] = true
		case e.Kind == vault.KindFile:
			m["size"], m["sha256"] = e.Size, e.SHA256
		}
		list = append(list, m)
	}
	canon, err := contract.CanonicalOf(map[string]any{"entries": list})
	if err != nil {
		return "", vault.Errorf(vault.CodeIO, "the source listing cannot be encoded")
	}
	return vault.Revision(canon), nil
}

// SourceHead computes the source head of the vault bound to s: the digest of
// the sorted listing of every entry under .forgia (path, kind, size,
// SHA-256), with exactly .forgia/.authoring.lock,
// .forgia/archive/.archive.lock, .forgia/logs/ and .forgia/run/ left out. It
// reads through the store and its policy; a denied path is listed by path and
// kind and never read.
func SourceHead(ctx context.Context, s *vault.Store) (string, error) {
	b := &builder{ctx: ctx, s: s}
	if _, err := s.Policy(); err != nil {
		return "", err
	}
	if err := b.list(); err != nil {
		return "", err
	}
	if len(b.listFailed) > 0 {
		return "", b.listFailed[0].err
	}
	return headDigest(b.inv.entries)
}
