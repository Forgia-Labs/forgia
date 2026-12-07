package archive

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"math"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

// packReader is an open pack whose central directory passed the ZIP safety
// rules of section 8. Packs are opened only through openPack.
type packReader struct {
	h     *vault.ReadHandle
	zr    *zip.Reader
	lim   Limits
	files map[string]*zip.File
	read  int64 // cumulative decompressed bytes
}

func (p *packReader) Close() error { return p.h.Close() }

func zipErr(rule, format string, args ...any) error {
	return errf(vault.CodeConflict, rule, format, args...)
}

// openPack opens rel (through openFile, label name) and applies every ZIP
// safety rule in order; the first violation names a rule ID.
func openPack(ctx context.Context, s *vault.Store, k Kit, name, rel string, lim Limits) (*packReader, error) {
	h, err := openFile(ctx, s, k, name, rel, MaxPackBytes)
	if err != nil {
		return nil, err
	}
	p, err := newPackReader(h, lim)
	if err != nil {
		_ = h.Close()
		return nil, err
	}
	return p, nil
}

func newPackReader(h *vault.ReadHandle, lim Limits) (*packReader, error) {
	zr, err := zip.NewReader(h, h.Size())
	if err != nil {
		return nil, errCause(vault.CodeConflict, "zip_invalid", err, "the pack is not a readable ZIP file")
	}
	if zr.Comment != "" {
		return nil, zipErr("zip_comment", "the pack has a ZIP comment")
	}
	if len(zr.File) > lim.MaxMembers {
		return nil, zipErr("zip_too_many", "the pack has more than %d entries", lim.MaxMembers)
	}
	p := &packReader{h: h, zr: zr, lim: lim, files: make(map[string]*zip.File, len(zr.File))}
	seen := make(map[string]bool, len(zr.File))
	var total uint64
	for _, f := range zr.File {
		if _, _, err := splitMember(f.Name); err != nil {
			return nil, zipErr("zip_name", "an entry name is invalid (%d bytes)", len(f.Name))
		}
		low := strings.ToLower(f.Name)
		if seen[low] {
			return nil, zipErr("zip_duplicate", "entry %q duplicates another entry (case-insensitive)", f.Name)
		}
		seen[low] = true
		if !f.Mode().IsRegular() {
			return nil, zipErr("zip_non_regular", "entry %q is not a regular file", f.Name)
		}
		if f.Flags&0x1 != 0 {
			return nil, zipErr("zip_encrypted", "entry %q is encrypted", f.Name)
		}
		if f.Method != zip.Store && f.Method != zip.Deflate {
			return nil, zipErr("zip_method", "entry %q uses compression method %d", f.Name, f.Method)
		}
		if f.Method == zip.Store && f.CompressedSize64 != f.UncompressedSize64 {
			return nil, zipErr("zip_size_mismatch", "stored entry %q declares different compressed and uncompressed sizes", f.Name)
		}
		if f.UncompressedSize64 > uint64(lim.MaxMemberBytes) {
			return nil, zipErr("zip_member_size", "entry %q exceeds %d bytes", f.Name, lim.MaxMemberBytes)
		}
		if f.Method == zip.Deflate && ratioExceeded(f.UncompressedSize64, f.CompressedSize64, uint64(lim.MaxRatio)) {
			return nil, zipErr("zip_ratio", "entry %q exceeds the compression ratio limit", f.Name)
		}
		total += f.UncompressedSize64
		p.files[f.Name] = f
	}
	if total > uint64(lim.MaxTotalBytes) {
		return nil, zipErr("zip_total_size", "the declared total exceeds %d bytes", lim.MaxTotalBytes)
	}
	return p, nil
}

// ratioExceeded is the reader side of the single predicate (decision 12).
func ratioExceeded(uncompressed, compressed, ratio uint64) bool {
	if compressed == 0 {
		return uncompressed > 0
	}
	if compressed > math.MaxUint64/ratio {
		return false
	}
	return uncompressed > ratio*compressed
}

// memberReader streams one member with the caps of section 8 and tracks size
// and SHA-256; when want is set, the final Read reports member_mismatch if the
// content differs.
type memberReader struct {
	ctx  context.Context
	p    *packReader
	rc   io.ReadCloser
	f    *zip.File
	want *MemberRef
	h    hash.Hash
	n    int64
	err  error
	done bool
}

func (p *packReader) openMember(ctx context.Context, f *zip.File, want *MemberRef) (*memberReader, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, errCause(vault.CodeConflict, "zip_invalid", err, "open entry")
	}
	return &memberReader{ctx: ctx, p: p, rc: rc, f: f, want: want, h: sha256.New()}, nil
}

func (m *memberReader) Read(b []byte) (int, error) {
	if m.err != nil {
		return 0, m.err
	}
	if err := m.ctx.Err(); err != nil {
		m.err = err
		return 0, err
	}
	n, err := m.rc.Read(b)
	if n > 0 {
		declared := int64(m.f.UncompressedSize64)
		m.n += int64(n)
		m.p.read += int64(n)
		m.h.Write(b[:n])
		switch {
		case m.n > declared:
			m.err = zipErr("zip_size_mismatch", "entry %q yields more data than its declared size", m.f.Name)
		case m.p.read > m.p.lim.MaxTotalBytes:
			m.err = zipErr("zip_total_size", "the decompressed bytes of the pack exceed %d", m.p.lim.MaxTotalBytes)
		case m.want != nil && m.n > m.want.Size:
			m.err = errf(vault.CodeConflict, "member_mismatch", "member %q is larger than recorded", m.f.Name)
		}
		if m.err != nil {
			return 0, m.err
		}
	}
	if err == io.EOF {
		m.done = true
		if m.n != int64(m.f.UncompressedSize64) {
			m.err = zipErr("zip_size_mismatch", "entry %q is shorter than its declared size", m.f.Name)
		} else if m.want != nil && (m.n != m.want.Size || m.sum() != m.want.SHA256) {
			m.err = errf(vault.CodeConflict, "member_mismatch", "member %q differs from its recorded size or digest", m.f.Name)
		}
		if m.err != nil {
			return n, m.err
		}
		return n, io.EOF
	}
	if err != nil {
		if _, ok := RuleOf(err); ok {
			m.err = err
		} else if ctxErr := m.ctx.Err(); ctxErr != nil {
			m.err = ctxErr
		} else {
			m.err = decodeError(m.f.Name, err)
		}
		return n, m.err
	}
	return n, nil
}

func (m *memberReader) sum() string { return hex.EncodeToString(m.h.Sum(nil)) }

func (m *memberReader) Close() error { return m.rc.Close() }

// ownedMemberReader closes the pack together with the member.
type ownedMemberReader struct {
	*memberReader
	p *packReader
}

func (o ownedMemberReader) Close() error {
	return joinErr(o.memberReader.Close(), o.p.Close())
}

func joinErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// OpenPackMember streams ONE member of ONE named pack. It applies the ZIP
// safety rules, requires the entry to exist, caps the output at want.Size (+1
// detected) and the final Read returns member_mismatch when size or SHA-256
// differs from want. It does not hash the whole pack.
func OpenPackMember(ctx context.Context, s *vault.Store, k Kit, packRel string, want MemberRef, lim Limits) (io.ReadCloser, error) {
	lim, err := lim.resolve()
	if err != nil {
		return nil, err
	}
	p, err := openPack(ctx, s, k, "pack.member", packRel, lim)
	if err != nil {
		return nil, err
	}
	rc, err := p.member(ctx, want)
	if err != nil {
		_ = p.Close()
		return nil, err
	}
	return ownedMemberReader{rc, p}, nil
}

// member opens the entry named by want after checking its declared size.
func (p *packReader) member(ctx context.Context, want MemberRef) (*memberReader, error) {
	f, ok := p.files[want.Member]
	if !ok {
		return nil, errf(vault.CodeConflict, "member_missing", "member %q is not in the pack", want.Member)
	}
	if int64(f.UncompressedSize64) != want.Size {
		return nil, errf(vault.CodeConflict, "member_mismatch", "member %q declares a size different from the recorded one", want.Member)
	}
	return p.openMember(ctx, f, &want)
}

// decodeError classifies a failure of the decoder: more or fewer bytes than
// declared is zip_size_mismatch, a checksum or a corrupt stream member_mismatch.
func decodeError(name string, err error) error {
	switch {
	case errors.Is(err, zip.ErrFormat), errors.Is(err, io.ErrUnexpectedEOF):
		return errCause(vault.CodeConflict, "zip_size_mismatch", err, "entry %q does not yield its declared size", name)
	default:
		return errCause(vault.CodeConflict, "member_mismatch", err, "member %q cannot be decoded", name)
	}
}
