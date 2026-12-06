package archive

import (
	"context"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/vault"
)

// PackExpect is what a caller knows about a pack; zero fields are not checked.
type PackExpect struct {
	SHA256        string
	Size          int64
	MembersDigest string
	Members       []MemberRef
}

// PackInfo is the verified content of a pack; Name is the file stem.
type PackInfo struct {
	Name, SHA256  string
	Size          int64
	Members       []MemberRef
	MembersDigest string
}

// VerifyPack applies the ZIP safety rules, checks size and SHA-256 of the file
// and decompresses and hashes every member. It takes no vault lock.
func VerifyPack(ctx context.Context, s *vault.Store, k Kit, rel string, e PackExpect, lim Limits) (*PackInfo, error) {
	lim, err := lim.resolve()
	if err != nil {
		return nil, err
	}
	p, err := openPack(ctx, s, k, "verify.pack", rel, lim)
	if err != nil {
		return nil, err
	}
	defer p.Close()
	size := p.h.Size()
	if e.Size != 0 && size != e.Size {
		return nil, errf(vault.CodeConflict, "pack_mismatch", "pack size %d differs from the recorded %d", size, e.Size)
	}
	res, err := hashFile(ctx, s, k, "verify.pack.hash", rel, MaxPackBytes)
	if err != nil {
		return nil, err
	}
	if e.SHA256 != "" && res.SHA256 != e.SHA256 {
		return nil, errf(vault.CodeConflict, "pack_mismatch", "pack SHA-256 differs from the recorded one")
	}
	if res.Size != size {
		return nil, errf(vault.CodeConflict, "pack_mismatch", "pack changed while it was verified")
	}
	names := make([]string, 0, len(p.files))
	for n := range p.files {
		names = append(names, n)
	}
	sort.Strings(names)
	refs := make([]MemberRef, 0, len(names))
	for _, n := range names {
		f := p.files[n]
		mr, err := p.openMember(ctx, f, nil)
		if err != nil {
			return nil, err
		}
		_, err = io.Copy(io.Discard, mr)
		_ = mr.Close()
		if err != nil {
			return nil, err
		}
		_, logical, _ := splitMember(n)
		refs = append(refs, MemberRef{Member: n, LogicalPath: logical, SHA256: mr.sum(), Size: mr.n})
	}
	digest, err := MembersDigest(refs)
	if err != nil {
		return nil, err
	}
	if e.MembersDigest != "" && digest != e.MembersDigest {
		return nil, errf(vault.CodeConflict, "pack_members_mismatch", "the member digest differs from the recorded one")
	}
	if e.Members != nil && !sameMembers(refs, e.Members) {
		return nil, errf(vault.CodeConflict, "pack_members_mismatch", "the member list differs from the recorded one")
	}
	name := strings.TrimSuffix(path.Base(rel), ".zip")
	return &PackInfo{Name: name, SHA256: res.SHA256, Size: size, Members: refs, MembersDigest: digest}, nil
}

func sameMembers(got, want []MemberRef) bool {
	if len(got) != len(want) {
		return false
	}
	w := append([]MemberRef(nil), want...)
	sort.Slice(w, func(i, j int) bool { return w[i].Member < w[j].Member })
	for i := range got {
		if got[i].Member != w[i].Member || got[i].SHA256 != w[i].SHA256 || got[i].Size != w[i].Size {
			return false
		}
	}
	return true
}
