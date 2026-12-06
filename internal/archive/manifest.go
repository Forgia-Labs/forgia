package archive

import (
	"sort"
	"strings"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
)

// File is one file of an item: logical path (relative to .forgia/), digest, size.
type File struct {
	LogicalPath, SHA256 string
	Size                int64
}

// Manifest is the identity-bearing description of an item revision.
type Manifest struct {
	Kind, ID, FD string
	Files        []File
}

type fileJSON struct {
	LogicalPath string `json:"logical_path"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
}

type manifestJSON struct {
	Kind  string     `json:"kind"`
	ID    string     `json:"id"`
	FD    string     `json:"fd,omitempty"`
	Files []fileJSON `json:"files"`
}

func sortedFiles(files []File) []File {
	out := append([]File(nil), files...)
	sort.Slice(out, func(i, j int) bool { return out[i].LogicalPath < out[j].LogicalPath })
	return out
}

// Canonical returns the canonical manifest document (no newline), files
// sorted by logical path bytes.
func (m Manifest) Canonical() ([]byte, error) {
	switch m.Kind {
	case KindFD, KindLegacyFD:
		if m.FD != "" || vault.ValidateID(vault.DocFD, m.ID) != nil {
			return nil, invalid("manifest of kind %s needs a valid FD id and no fd", m.Kind)
		}
	case KindSDD:
		if vault.ValidateID(vault.DocFD, m.FD) != nil || vault.ValidateID(vault.DocSDD, m.ID) != nil {
			return nil, invalid("manifest of kind sdd needs valid fd and id")
		}
	default:
		return nil, invalid("unknown manifest kind %q", m.Kind)
	}
	files := sortedFiles(m.Files)
	doc := manifestJSON{Kind: m.Kind, ID: m.ID, FD: m.FD, Files: make([]fileJSON, len(files))}
	for i, f := range files {
		doc.Files[i] = fileJSON{f.LogicalPath, f.SHA256, f.Size}
	}
	return contract.CanonicalOf(doc)
}

// Revision is the item revision: contract.Digest of the manifest document.
func (m Manifest) Revision() (string, error) {
	c, err := m.Canonical()
	if err != nil {
		return "", err
	}
	return contract.Digest(c)
}

// MemberRef describes one pack member.
type MemberRef struct {
	Member, LogicalPath, SHA256 string
	Size                        int64
}

// MembersDigest is contract.Digest of {"members":[{member,sha256,size}...]}
// sorted by member; it does not depend on the input order.
func MembersDigest(m []MemberRef) (string, error) {
	type mj struct {
		Member string `json:"member"`
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	}
	list := append([]MemberRef(nil), m...)
	sort.Slice(list, func(i, j int) bool { return list[i].Member < list[j].Member })
	doc := struct {
		Members []mj `json:"members"`
	}{Members: make([]mj, len(list))}
	for i, r := range list {
		doc.Members[i] = mj{r.Member, r.SHA256, r.Size}
	}
	c, err := contract.CanonicalOf(doc)
	if err != nil {
		return "", err
	}
	return contract.Digest(c)
}

// FilesFromMembers returns the files of one item revision: the members whose
// name starts with "<itemRevision>/", prefix stripped, sorted. An empty result
// is an error.
func FilesFromMembers(members []MemberRef, itemRevision string) ([]File, error) {
	prefix := itemRevision + "/"
	var out []File
	for _, m := range members {
		if strings.HasPrefix(m.Member, prefix) {
			out = append(out, File{LogicalPath: strings.TrimPrefix(m.Member, prefix), SHA256: m.SHA256, Size: m.Size})
		}
	}
	if len(out) == 0 {
		return nil, errf(vault.CodeInvalidInput, "item_unresolved", "no member belongs to item revision %s", itemRevision)
	}
	return sortedFiles(out), nil
}
