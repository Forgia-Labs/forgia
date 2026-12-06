package archive

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/forgia-labs/forgia/internal/vault"
)

// smallMember is the size up to which a member is compressed once in memory.
const smallMember = 1 << 20

// PackWriteMember is one member to write. Open must read through openFile
// (decision 21); it is called once for a member up to 1 MiB and twice above.
type PackWriteMember struct {
	Member, LogicalPath, SHA256 string
	Size                        int64
	Open                        func() (io.ReadCloser, error)
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// WritePack writes a ZIP pack: members sorted by member name, fixed Modified
// (converted to UTC and truncated to seconds), mode 0644, no comment. The
// method is Deflate unless the deflate ratio would exceed the limit, then Store
// (decision 12); size and SHA-256 of every member are verified while streaming.
func WritePack(w io.Writer, members []PackWriteMember, modified time.Time, lim Limits) ([]MemberRef, error) {
	lim, err := lim.resolve()
	if err != nil {
		return nil, err
	}
	if len(members) > lim.MaxMembers {
		return nil, errf(vault.CodeInvalidInput, "zip_too_many", "a pack holds at most %d members, got %d", lim.MaxMembers, len(members))
	}
	list := append([]PackWriteMember(nil), members...)
	sort.Slice(list, func(i, j int) bool { return list[i].Member < list[j].Member })
	var total int64
	seen := make(map[string]bool, len(list))
	for _, m := range list {
		_, logical, err := splitMember(m.Member)
		if err != nil || logical != m.LogicalPath {
			return nil, errf(vault.CodeInvalidInput, "zip_name", "member %q is not <item revision>/<logical_path>", m.Member)
		}
		low := strings.ToLower(m.Member)
		if seen[low] {
			return nil, errf(vault.CodeInvalidInput, "zip_duplicate", "member %q duplicates another member (case-insensitive)", m.Member)
		}
		seen[low] = true
		if m.Size < 0 || m.Size > lim.MaxMemberBytes {
			return nil, errf(vault.CodeInvalidInput, "zip_member_size", "member %q exceeds %d bytes", m.Member, lim.MaxMemberBytes)
		}
		if !validRev(m.SHA256) || m.Open == nil {
			return nil, invalid("member %q needs a digest and an opener", m.Member)
		}
		total += m.Size
		if total > lim.MaxTotalBytes {
			return nil, errf(vault.CodeInvalidInput, "zip_total_size", "a pack holds at most %d uncompressed bytes", lim.MaxTotalBytes)
		}
	}
	mod := modified.UTC().Truncate(time.Second)
	zw := zip.NewWriter(w)
	refs := make([]MemberRef, 0, len(list))
	for _, m := range list {
		if err := writeMember(zw, m, mod, lim.MaxRatio); err != nil {
			return nil, err
		}
		refs = append(refs, MemberRef{Member: m.Member, LogicalPath: m.LogicalPath, SHA256: m.SHA256, Size: m.Size})
	}
	if err := zw.Close(); err != nil {
		return nil, errCause(vault.CodeIO, "", err, "finish the pack")
	}
	return refs, nil
}

// rawHeader builds the header of a raw entry. CreateRaw does not derive the
// time fields, so the DOS date and time and the extended-timestamp extra
// field are written here (UTC, whole seconds: deterministic).
func rawHeader(name string, method uint16, mod time.Time, crc uint32, comp, size int64) *zip.FileHeader {
	fh := &zip.FileHeader{Name: name, Method: method, Modified: mod, CRC32: crc,
		CompressedSize64: uint64(comp), UncompressedSize64: uint64(size)}
	year := mod.Year()
	if year < 1980 {
		year = 1980
	}
	fh.ModifiedDate = uint16(mod.Day() + int(mod.Month())<<5 + (year-1980)<<9)
	fh.ModifiedTime = uint16(mod.Second()/2 + mod.Minute()<<5 + mod.Hour()<<11)
	var extra [9]byte
	binary.LittleEndian.PutUint16(extra[0:], 0x5455)
	binary.LittleEndian.PutUint16(extra[2:], 5)
	extra[4] = 1
	binary.LittleEndian.PutUint32(extra[5:], uint32(mod.Unix()))
	fh.Extra = extra[:]
	fh.SetMode(0o644)
	for i := 0; i < len(name); i++ {
		if name[i] >= 0x80 {
			fh.Flags |= 0x800 // general purpose bit 11: the name is UTF-8
			break
		}
	}
	return fh
}

func mismatch(m PackWriteMember) error {
	return errf(vault.CodeConflict, "member_mismatch", "the source of member %q differs from its recorded size or digest", m.Member)
}

func writeMember(zw *zip.Writer, m PackWriteMember, mod time.Time, ratio int) error {
	if m.Size <= smallMember {
		rc, err := m.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(rc, m.Size+1))
		_ = rc.Close()
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		if int64(len(data)) != m.Size || hex.EncodeToString(sum[:]) != m.SHA256 {
			return mismatch(m)
		}
		var cbuf bytes.Buffer
		fw, err := flate.NewWriter(&cbuf, flate.DefaultCompression)
		if err != nil {
			return errCause(vault.CodeIO, "", err, "compress member")
		}
		if _, err := fw.Write(data); err != nil {
			return errCause(vault.CodeIO, "", err, "compress member")
		}
		if err := fw.Close(); err != nil {
			return errCause(vault.CodeIO, "", err, "compress member")
		}
		method, payload := zip.Deflate, cbuf.Bytes()
		if useStore(m.Size, int64(len(payload)), ratio) {
			method, payload = zip.Store, data
		}
		out, err := zw.CreateRaw(rawHeader(m.Member, method, mod, crc32.ChecksumIEEE(data), int64(len(payload)), m.Size))
		if err != nil {
			return errCause(vault.CodeIO, "", err, "write member header")
		}
		if _, err := out.Write(payload); err != nil {
			return errCause(vault.CodeIO, "", err, "write member")
		}
		return nil
	}
	// counting first pass, then the writing pass
	cw := &countingWriter{w: io.Discard}
	comp, crc, err := streamMember(m, cw, true)
	if err != nil {
		return err
	}
	method := zip.Deflate
	if useStore(m.Size, comp, ratio) {
		method, comp = zip.Store, m.Size
	}
	out, err := zw.CreateRaw(rawHeader(m.Member, method, mod, crc, comp, m.Size))
	if err != nil {
		return errCause(vault.CodeIO, "", err, "write member header")
	}
	got, crc2, err := streamMember(m, out, method == zip.Deflate)
	if err != nil {
		return err
	}
	if got != comp || crc2 != crc {
		return mismatch(m)
	}
	return nil
}

// useStore is the single predicate of decision 12 (the reader uses the same).
func useStore(uncompressed, compressed int64, ratio int) bool {
	return uncompressed > int64(ratio)*compressed
}

// streamMember streams the member into dst (deflated or raw), verifying size
// and SHA-256, and returns the bytes written to dst and the CRC-32.
func streamMember(m PackWriteMember, dst io.Writer, compress bool) (int64, uint32, error) {
	rc, err := m.Open()
	if err != nil {
		return 0, 0, err
	}
	defer rc.Close()
	cw := &countingWriter{w: dst}
	var sink io.Writer = cw
	var fw *flate.Writer
	if compress {
		if fw, err = flate.NewWriter(cw, flate.DefaultCompression); err != nil {
			return 0, 0, errCause(vault.CodeIO, "", err, "compress member")
		}
		sink = fw
	}
	h := sha256.New()
	crc := crc32.NewIEEE()
	var n int64
	buf := make([]byte, 64<<10)
	src := io.LimitReader(rc, m.Size+1)
	for {
		k, rerr := src.Read(buf)
		if k > 0 {
			n += int64(k)
			h.Write(buf[:k])
			crc.Write(buf[:k])
			if _, werr := sink.Write(buf[:k]); werr != nil {
				return 0, 0, errCause(vault.CodeIO, "", werr, "write member")
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return 0, 0, rerr
		}
	}
	if fw != nil {
		if err := fw.Close(); err != nil {
			return 0, 0, errCause(vault.CodeIO, "", err, "compress member")
		}
	}
	if n != m.Size || hex.EncodeToString(h.Sum(nil)) != m.SHA256 {
		return 0, 0, mismatch(m)
	}
	return cw.n, crc.Sum32(), nil
}
