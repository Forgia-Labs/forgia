package steering

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"math"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

// Package is a package ZIP that passed every rule, held in memory.
type Package struct {
	Manifest Manifest
	// PackageDigest is the SHA-256 of the raw steering.json member: it
	// identifies the content. ArchiveSHA256 is the SHA-256 of the ZIP bytes: it
	// identifies the transfer.
	PackageDigest string
	ArchiveSHA256 string
	ArchiveSize   int64

	manifest []byte
	data     map[string][]byte // verified member bytes by package path
}

// ReadPackage checks a package ZIP as untrusted input and returns it only
// when every rule holds: the archive digest, the ZIP structure, the manifest,
// and the size and SHA-256 of every member, with no member the manifest does
// not list. It reads no file and no vault. The first failure is returned as a
// precondition failure with its rule ID.
func ReadPackage(zipBytes []byte, wantArchiveSHA256 string) (*Package, error) {
	if len(zipBytes) > MaxArchiveBytes {
		return nil, fail("steering_archive_size", "", "the archive exceeds %d bytes", MaxArchiveBytes)
	}
	sum := vault.Revision(zipBytes)
	if !sha256RE.MatchString(wantArchiveSHA256) {
		return nil, fail("steering_archive_digest", "", "the expected archive SHA-256 is missing or not 64 lowercase hex digits")
	}
	if sum != wantArchiveSHA256 {
		return nil, fail("steering_archive_digest", "", "the archive hashes to %s, not to the expected SHA-256", sum)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil && !(errors.Is(err, zip.ErrInsecurePath) && zr != nil) {
		return nil, fail("zip_invalid", "", "the archive is not a readable ZIP file")
	}
	if zr.Comment != "" {
		return nil, fail("zip_comment", "", "the archive has a ZIP comment")
	}
	if len(zr.File) > MaxMembers {
		return nil, fail("zip_too_many", "", "the archive has more than %d entries", MaxMembers)
	}
	entries := make(map[string]*zip.File, len(zr.File))
	seen := make(map[string]bool, len(zr.File))
	var total uint64
	for _, f := range zr.File {
		if !ValidPackagePath(f.Name) {
			return nil, fail("zip_name", "", "an entry name is not a valid package path (%d bytes)", len(f.Name))
		}
		low := strings.ToLower(f.Name)
		if seen[low] {
			return nil, fail("zip_duplicate", f.Name, "the entry duplicates another entry (case-insensitive)")
		}
		seen[low] = true
		switch {
		case !f.Mode().IsRegular():
			return nil, fail("zip_non_regular", f.Name, "the entry is not a regular file")
		case f.Flags&0x1 != 0:
			return nil, fail("zip_encrypted", f.Name, "the entry is encrypted")
		case f.Method != zip.Store && f.Method != zip.Deflate:
			return nil, fail("zip_method", f.Name, "the entry uses compression method %d", f.Method)
		case f.Method == zip.Store && f.CompressedSize64 != f.UncompressedSize64:
			return nil, fail("zip_size_mismatch", f.Name, "the stored entry declares different compressed and uncompressed sizes")
		case f.UncompressedSize64 > MaxMemberBytes:
			return nil, fail("zip_member_size", f.Name, "the entry exceeds %d bytes", MaxMemberBytes)
		case f.Method == zip.Deflate && ratioExceeded(f.UncompressedSize64, f.CompressedSize64):
			return nil, fail("zip_ratio", f.Name, "the entry exceeds the compression ratio limit")
		}
		total += f.UncompressedSize64
		entries[f.Name] = f
	}
	if total > MaxTotalBytes {
		return nil, fail("zip_total_size", "", "the declared total exceeds %d bytes", MaxTotalBytes)
	}

	mf, ok := entries[ManifestName]
	if !ok {
		return nil, fail("steering_manifest_missing", ManifestName, "the archive has no steering.json at its root")
	}
	if mf.UncompressedSize64 > MaxManifestBytes {
		return nil, fail("steering_manifest_invalid", ManifestName, "the manifest exceeds %d bytes", MaxManifestBytes)
	}
	raw, err := readEntry(mf)
	if err != nil {
		return nil, err
	}
	man, issues := ParseManifest(raw)
	if len(issues) > 0 {
		return nil, failAll(issues)
	}
	files := man.files()
	listed := make(map[string]bool, len(files))
	for _, f := range files {
		listed[f.Path] = true
	}
	for _, f := range zr.File {
		if f.Name != ManifestName && !listed[f.Name] {
			return nil, fail("steering_undeclared_member", f.Name, "the manifest does not list this entry")
		}
	}
	pkg := &Package{Manifest: man, PackageDigest: vault.Revision(raw), ArchiveSHA256: sum, ArchiveSize: int64(len(zipBytes)),
		manifest: raw, data: make(map[string][]byte, len(files))}
	for _, f := range files {
		e, ok := entries[f.Path]
		if !ok {
			return nil, fail("steering_member_missing", f.Path, "the archive does not hold this listed file")
		}
		if int64(e.UncompressedSize64) != f.Size {
			return nil, fail("steering_member_mismatch", f.Path, "the entry size differs from the manifest")
		}
		data, err := readEntry(e)
		if err != nil {
			return nil, err
		}
		if vault.Revision(data) != f.SHA256 {
			return nil, fail("steering_member_mismatch", f.Path, "the entry SHA-256 differs from the manifest")
		}
		pkg.data[f.Path] = data
	}
	return pkg, nil
}

// readEntry returns exactly the declared bytes of one entry. The declared
// sizes were bounded by the caller, so the bytes read are bounded too.
func readEntry(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, fail("zip_invalid", f.Name, "the entry cannot be opened")
	}
	defer rc.Close()
	declared := int64(f.UncompressedSize64)
	data, err := io.ReadAll(io.LimitReader(rc, declared+1))
	switch {
	case errors.Is(err, zip.ErrFormat), errors.Is(err, io.ErrUnexpectedEOF), err == nil && int64(len(data)) != declared:
		return nil, fail("zip_size_mismatch", f.Name, "the entry does not yield its declared size")
	case err != nil:
		return nil, fail("steering_member_mismatch", f.Name, "the entry cannot be decoded")
	}
	return data, nil
}

// ratioExceeded is the predicate of internal/archive for a deflated entry.
func ratioExceeded(uncompressed, compressed uint64) bool {
	if compressed == 0 {
		return uncompressed > 0
	}
	if compressed > math.MaxUint64/MaxRatio {
		return false
	}
	return uncompressed > MaxRatio*compressed
}
