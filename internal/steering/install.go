package steering

import (
	"bytes"
	"context"
	"io"
	"path"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// Receipt marks an installed version as complete. It is written last and
// records both digests of the package that was installed.
type Receipt struct {
	Schema, ID, Version, PackageDigest, ArchiveSHA256 string
	ArchiveSize                                       int64
}

func (r Receipt) encode() ([]byte, error) {
	return canonicalLine(map[string]any{"schema": r.Schema, "id": r.ID, "version": r.Version,
		"package_digest": r.PackageDigest, "archive_sha256": r.ArchiveSHA256, "archive_size": r.ArchiveSize})
}

// canonicalLine is canonical JSON followed by one newline.
func canonicalLine(v any) ([]byte, error) {
	b, err := contract.CanonicalOf(v)
	if err != nil {
		return nil, vault.Errorf(vault.CodeIO, "encode steering record")
	}
	return append(b, '\n'), nil
}

// parseCanonical parses bytes that must be canonical JSON plus one newline
// holding exactly the named members.
func parseCanonical(raw []byte, members ...string) (*contract.Value, bool) {
	tree, err := contract.ParseStrict(raw)
	if err != nil || !bytes.Equal(append(tree.Serialize(), '\n'), raw) || len(tree.Members) != len(members) {
		return nil, false
	}
	for _, k := range members {
		if tree.Get(k) == nil {
			return nil, false
		}
	}
	return tree, true
}

func strOf(v *contract.Value, key string) string {
	if m := v.Get(key); m != nil && m.Kind == contract.KindString {
		return m.Str
	}
	return ""
}

func parseReceipt(raw []byte) (Receipt, bool) {
	tree, ok := parseCanonical(raw, "schema", "id", "version", "package_digest", "archive_sha256", "archive_size")
	if !ok {
		return Receipt{}, false
	}
	r := Receipt{Schema: strOf(tree, "schema"), ID: strOf(tree, "id"), Version: strOf(tree, "version"),
		PackageDigest: strOf(tree, "package_digest"), ArchiveSHA256: strOf(tree, "archive_sha256")}
	n := tree.Get("archive_size")
	if n.Kind != contract.KindInt || n.Int < 0 || n.Int > MaxArchiveBytes {
		return Receipt{}, false
	}
	r.ArchiveSize = n.Int
	ok = r.Schema == SchemaReceipt && ValidID(r.ID) && ValidVersion(r.Version) &&
		sha256RE.MatchString(r.PackageDigest) && sha256RE.MatchString(r.ArchiveSHA256)
	return r, ok
}

// installed is one complete version: its receipt and its manifest, already
// checked against each other and against the identity asked for.
type installed struct {
	rec Receipt
	man Manifest
}

// unusable reports a store error that means "the file is not the expected
// regular file" (missing, oversized or not regular), as opposed to a policy
// or I/O failure.
func unusable(err error) bool {
	c := vault.CodeOf(err)
	return c == vault.CodeInvalidInput || c == vault.CodeConflict
}

// loadVersion reads the receipt and the manifest of id@version. It returns
// nil without an error when the version has no receipt (not installed or
// incomplete). A receipt or manifest that is not valid, names another
// identity, or a manifest that does not hash to the receipt's package digest,
// is a precondition failure (steering_modified).
func loadVersion(ctx context.Context, s *vault.Store, id, version string) (*installed, error) {
	rp, mp := receiptPath(id, version), manifestPath(id, version)
	doc, err := s.ReadFile(ctx, rp, MaxManifestBytes)
	if vault.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		if unusable(err) {
			return nil, fail("steering_modified", rp, "the receipt cannot be read as a regular file")
		}
		return nil, err
	}
	rec, ok := parseReceipt(doc.Data)
	if !ok || rec.ID != id || rec.Version != version {
		return nil, fail("steering_modified", rp, "the receipt is not a valid receipt of this version")
	}
	mdoc, err := s.ReadFile(ctx, mp, MaxManifestBytes)
	if err != nil {
		if unusable(err) {
			return nil, fail("steering_modified", mp, "the manifest is missing or is not a regular file")
		}
		return nil, err
	}
	if mdoc.Revision != rec.PackageDigest {
		return nil, fail("steering_modified", mp, "the manifest does not hash to the package digest of its receipt")
	}
	man, issues := ParseManifest(mdoc.Data)
	if len(issues) > 0 || man.ID != id || man.Version != version {
		return nil, fail("steering_modified", mp, "the manifest is not a valid manifest of this version")
	}
	return &installed{rec: rec, man: man}, nil
}

// checkFile compares one materialized file with the size and SHA-256 its
// manifest declares. The issue is nil when they are equal.
func checkFile(ctx context.Context, s *vault.Store, dir string, f File) (*contract.Issue, error) {
	rel := dir + "/" + f.Path
	res, err := s.HashFile(ctx, rel, MaxMemberBytes)
	switch {
	case err != nil && unusable(err):
		is := issue("steering_modified", rel, "the file is missing or is not a regular file of the declared size")
		return &is, nil
	case err != nil:
		return nil, err
	case res.Size != f.Size || res.SHA256 != f.SHA256:
		is := issue("steering_modified", rel, "the file differs from the size or SHA-256 in its manifest")
		return &is, nil
	}
	return nil, nil
}

// verifyTree checks every document and example of an installed version.
func verifyTree(ctx context.Context, s *vault.Store, in *installed) ([]contract.Issue, error) {
	var issues []contract.Issue
	dir := versionDir(in.man.ID, in.man.Version)
	for _, f := range in.man.files() {
		is, err := checkFile(ctx, s, dir, f)
		if err != nil {
			return nil, err
		}
		if is != nil {
			issues = append(issues, *is)
		}
	}
	return issues, nil
}

// Install materializes a verified package under
// .forgia/steering/<id>/<version>/ and writes its receipt last. It holds the
// vault lock. Before the first write it checks the project policy for every
// path and that no target holds other content; a refusal there changes
// nothing. It never replaces or removes a package file and never changes the
// active set. installed is false when the version was already complete.
//
// An interrupted install leaves files without a receipt; the same install run
// again verifies what is there and writes the rest.
func Install(ctx context.Context, s *vault.Store, pkg *Package) (rec Receipt, installedNow bool, err error) {
	id, version := pkg.Manifest.ID, pkg.Manifest.Version
	dir := versionDir(id, version)
	type target struct {
		rel, sha256 string
		data        []byte
	}
	targets := []target{{manifestPath(id, version), pkg.PackageDigest, pkg.manifest}}
	for _, f := range pkg.Manifest.files() {
		targets = append(targets, target{dir + "/" + f.Path, f.SHA256, pkg.data[f.Path]})
	}
	want := Receipt{Schema: SchemaReceipt, ID: id, Version: version, PackageDigest: pkg.PackageDigest,
		ArchiveSHA256: pkg.ArchiveSHA256, ArchiveSize: pkg.ArchiveSize}
	receipt, err := want.encode()
	if err != nil {
		return Receipt{}, false, err
	}

	err = s.WithLock(ctx, func(tx *vault.Tx) error {
		// Preflight, read-only: policy.
		g, err := tx.Policy()
		if err != nil {
			return err
		}
		rels := []string{receiptPath(id, version)}
		for _, t := range targets {
			rels = append(rels, t.rel)
		}
		if len(g.CheckWritePaths(ctx, rels)) > 0 || len(g.CheckReadPaths(ctx, rels)) > 0 {
			return vault.Errorf(vault.CodePolicyDenied, "steering_policy_denied: the project policy denies a path of this package")
		}
		// Preflight: a complete version is either this package or a conflict.
		cur, err := loadVersion(ctx, tx.Store, id, version)
		if err != nil {
			return err
		}
		if cur != nil {
			if cur.rec.PackageDigest != pkg.PackageDigest {
				return conflict("steering_version_conflict", "%s@%s is installed with other content", id, version)
			}
			issues, err := verifyTree(ctx, tx.Store, cur)
			if err != nil {
				return err
			}
			if len(issues) > 0 {
				return failAll(issues)
			}
			rec = cur.rec
			return nil
		}
		// Preflight: a target is absent, or holds exactly the declared bytes.
		absent := make([]bool, len(targets))
		for i, t := range targets {
			res, err := tx.HashFile(ctx, t.rel, MaxMemberBytes)
			switch {
			case vault.IsNotFound(err):
				absent[i] = true
			case err != nil && unusable(err), err == nil && (res.SHA256 != t.sha256 || res.Size != int64(len(t.data))):
				return conflict("steering_target_exists", "%s exists with other content", t.rel)
			case err != nil:
				return err
			}
		}
		// Write: leftovers of the store first, then the files, the receipt last.
		if err := tx.Mkdir(ctx, dir); err != nil {
			return err
		}
		dirs := map[string]bool{}
		for _, t := range targets {
			if d := path.Dir(t.rel); !dirs[d] {
				dirs[d] = true
				if _, err := tx.RemoveTemps(ctx, d); err != nil {
					return err
				}
			}
		}
		for i, t := range targets {
			if !absent[i] {
				continue
			}
			if i == 0 {
				if _, err := tx.Create(ctx, t.rel, t.data); err != nil {
					return err
				}
				continue
			}
			data := t.data
			if _, err := tx.CreateStream(ctx, t.rel, MaxMemberBytes, t.sha256, func(w io.Writer) error {
				_, werr := w.Write(data)
				return werr
			}); err != nil {
				return err
			}
		}
		if _, err := tx.Create(ctx, receiptPath(id, version), receipt); err != nil {
			return err
		}
		rec, installedNow = want, true
		return nil
	})
	if err != nil {
		return Receipt{}, false, err
	}
	return rec, installedNow, nil
}
