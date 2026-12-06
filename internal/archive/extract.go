package archive

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

// ExtractRequest names what to extract (exactly one of Ref and Release) and
// the absolute target directory, which must not exist.
type ExtractRequest struct{ Ref, Release, To string }

// ExtractResult reports the target and the totals written.
type ExtractResult struct {
	Dir          string
	Items, Files int
	Bytes        int64
}

func targetErr(rule, format string, args ...any) error {
	return errf(vault.CodeInvalidInput, rule, format, args...)
}

// Extract writes an item or a release below To as To/<item_revision>/<logical
// path>, outside the vault and never through the vault store. Everything is
// resolved and policy-checked before anything is created; on a failure only
// what Extract created is removed.
func Extract(ctx context.Context, s *vault.Store, k Kit, req ExtractRequest) (*ExtractResult, error) {
	if (req.Ref == "") == (req.Release == "") {
		return nil, invalid("exactly one of ref and release is required")
	}
	if _, err := k.limits(); err != nil {
		return nil, err
	}
	rs := NewResolver(s, k)
	var ls []*Located
	if req.Ref != "" {
		it, err := rs.Item(ctx, req.Ref)
		if err != nil {
			return nil, err
		}
		l, err := rs.Locate(ctx, it)
		if err != nil {
			return nil, err
		}
		ls = []*Located{l}
	} else {
		_, locs, err := rs.releaseLocated(ctx, req.Release)
		if err != nil {
			return nil, err
		}
		ls = locs
	}
	for _, l := range ls {
		for _, f := range l.Files {
			if err := s.CheckRead(vault.VaultDir + "/" + f.LogicalPath); err != nil {
				return nil, err
			}
		}
	}
	parent, base, err := checkTarget(s, req.To)
	if err != nil {
		return nil, err
	}
	return extractInto(ctx, rs, ls, parent, base, req.To)
}

// checkTarget validates To (decision 19) and returns its parent and base.
func checkTarget(s *vault.Store, to string) (parent, base string, err error) {
	if !filepath.IsAbs(to) || filepath.Clean(to) != to || to == string(filepath.Separator) {
		return "", "", targetErr("target_invalid", "the target must be an absolute, clean path below the file system root")
	}
	parent, base = filepath.Split(to)
	parent = filepath.Clean(parent)
	pfi, err := os.Lstat(parent)
	if err != nil {
		return "", "", targetErr("target_parent_invalid", "the parent of the target does not exist or cannot be inspected")
	}
	if pfi.Mode()&fs.ModeSymlink != 0 || !pfi.IsDir() {
		return "", "", targetErr("target_parent_invalid", "the parent of the target must be a directory and not a symlink")
	}
	if fi, err := os.Lstat(to); err == nil {
		if fi.Mode()&fs.ModeSymlink != 0 {
			return "", "", targetErr("target_symlink", "the target is a symlink")
		}
		return "", "", targetErr("target_exists", "the target already exists")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", "", errCause(vault.CodeIO, "", err, "inspect the target")
	}
	// the target must not lie inside the vault (ancestors are compared by identity)
	vfi, err := os.Stat(filepath.Join(s.RootPath(), vault.VaultDir))
	if err != nil {
		return "", "", errCause(vault.CodeIO, "", err, "inspect the vault")
	}
	real, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", "", targetErr("target_parent_invalid", "the parent of the target cannot be resolved")
	}
	for anc := real; ; anc = filepath.Dir(anc) {
		if afi, err := os.Stat(anc); err == nil && os.SameFile(afi, vfi) {
			return "", "", targetErr("target_in_vault", "the target lies inside the vault")
		}
		if anc == filepath.Dir(anc) {
			break
		}
	}
	return parent, base, nil
}

// extractor tracks what it created so a failure removes exactly that.
type extractor struct {
	sub   *os.Root
	files []string
	dirs  []string
	made  map[string]bool
}

func (x *extractor) mkdirs(dir string) error {
	if dir == "." || dir == "" {
		return nil
	}
	parts := strings.Split(dir, "/")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		if x.made[prefix] {
			continue
		}
		if err := x.sub.Mkdir(prefix, 0o700); err != nil {
			return errCause(vault.CodeIO, "", err, "create a directory in the target")
		}
		x.made[prefix] = true
		x.dirs = append(x.dirs, prefix)
	}
	return nil
}

func (x *extractor) writeFile(rel string, src io.Reader, size int64) (int64, error) {
	if err := x.mkdirs(path.Dir(rel)); err != nil {
		return 0, err
	}
	f, err := x.sub.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, errCause(vault.CodeIO, "", err, "create a file in the target")
	}
	x.files = append(x.files, rel)
	n, err := io.Copy(f, src)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, err
	}
	fi, err := x.sub.Stat(rel)
	if err != nil || fi.Size() != size || n != size {
		return 0, errf(vault.CodeIO, "member_mismatch", "the extracted file %s differs from its recorded size", rel)
	}
	return n, nil
}

// cleanupCreated removes only what Extract created, in reverse order: files,
// then directories, then the target itself.
func cleanupCreated(root, sub *os.Root, base string, files, dirs []string) error {
	var errs []error
	for i := len(files) - 1; i >= 0; i-- {
		if err := sub.Remove(files[i]); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	sort.Slice(dirs, func(i, j int) bool {
		return len(dirs[i]) > len(dirs[j]) || (len(dirs[i]) == len(dirs[j]) && dirs[i] > dirs[j])
	})
	for _, d := range dirs {
		if err := sub.Remove(d); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	_ = sub.Close()
	if err := root.Remove(base); err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func extractInto(ctx context.Context, rs *Resolver, ls []*Located, parent, base, to string) (res *ExtractResult, err error) {
	root, err := os.OpenRoot(parent)
	if err != nil {
		return nil, errCause(vault.CodeIO, "", err, "open the parent of the target")
	}
	if err := root.Mkdir(base, 0o700); err != nil {
		_ = root.Close()
		if errors.Is(err, fs.ErrExist) {
			return nil, targetErr("target_exists", "the target already exists")
		}
		return nil, errCause(vault.CodeIO, "", err, "create the target")
	}
	sub, err := root.OpenRoot(base)
	if err != nil {
		_ = root.Remove(base)
		_ = root.Close()
		return nil, errCause(vault.CodeIO, "", err, "open the target")
	}
	x := &extractor{sub: sub, made: map[string]bool{}}
	defer func() {
		if err != nil {
			if cerr := cleanupCreated(root, sub, base, x.files, x.dirs); cerr != nil {
				err = errors.Join(err, cerr)
			}
		} else {
			_ = sub.Close()
		}
		_ = root.Close()
	}()
	out := &ExtractResult{Dir: to}
	for _, l := range ls {
		out.Items++
		for _, f := range l.Files {
			rc, lf, oerr := rs.openLocated(ctx, l, f.LogicalPath)
			if oerr != nil {
				return nil, oerr
			}
			n, werr := x.writeFile(l.Item.ItemRevision+"/"+f.LogicalPath, rc, lf.Size)
			_ = rc.Close()
			if werr != nil {
				return nil, werr
			}
			out.Files++
			out.Bytes += n
		}
	}
	return out, nil
}
