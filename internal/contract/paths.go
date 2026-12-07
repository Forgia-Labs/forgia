package contract

import "path"

// Schema identifiers (the const value of the "schema" member).
const (
	SchemaFD        = "forgia.fd/v1"
	SchemaSDD       = "forgia.sdd/v1"
	SchemaLifecycle = "forgia.lifecycle/v1"
	SchemaBundle    = "forgia.bundle/v1"
)

// Size, count and depth limits.
const (
	// MaxContractBytes bounds every stored contract and lifecycle document.
	MaxContractBytes = 256 << 10
	// MaxMarkdownBytes bounds a paired Markdown file.
	MaxMarkdownBytes = 1 << 20
	// MaxStringBytes bounds every JSON string (in bytes, not code points).
	MaxStringBytes = 8192
	// MaxItems bounds every array of a contract.
	MaxItems = 500
	// MaxIssues bounds the schema issues reported for one document.
	MaxIssues = 50
	// MaxDepth bounds JSON nesting of contracts (the top-level object is depth 1).
	MaxDepth = 32
	// MaxBundleBytes and MaxBundleDepth bound a computed bundle, which embeds
	// a complete contract.
	MaxBundleBytes = 512 << 10
	MaxBundleDepth = 40
)

// SchemaIDPrefix is the common prefix of the $id of every schema.
const SchemaIDPrefix = "https://forgia-labs.github.io/forgia/schemas/v1/"

// PairPaths are the project-relative paths of one contract pair.
type PairPaths struct{ Dir, Markdown, JSON, Lifecycle, Pending string }

func pairPaths(dir, id string) PairPaths {
	return PairPaths{
		Dir:       dir,
		Markdown:  path.Join(dir, id+".md"),
		JSON:      path.Join(dir, id+".json"),
		Lifecycle: path.Join(dir, "lifecycle.json"),
		Pending:   path.Join(dir, "."+id+".md.pending"),
	}
}

// FDFiles returns .forgia/fd/<FD>/{<FD>.md,<FD>.json,lifecycle.json,.<FD>.md.pending}.
// The identifier is not validated here; callers use vault.ValidateID.
func FDFiles(fd string) PairPaths {
	return pairPaths(path.Join(".forgia", "fd", fd), fd)
}

// SDDFiles returns .forgia/fd/<FD>/sdd/<SDD>/{<SDD>.md,<SDD>.json,lifecycle.json,.<SDD>.md.pending}.
func SDDFiles(fd, sdd string) PairPaths {
	return pairPaths(path.Join(".forgia", "fd", fd, "sdd", sdd), sdd)
}
