package vault

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// MaxArtifactBytes bounds one authored architecture/context document.
const MaxArtifactBytes = 1 << 20

// maxContextNameBytes bounds a bounded-context name.
const maxContextNameBytes = 80

var contextNamePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`)

// ValidateContextName checks the canonical bounded-context name form.
func ValidateContextName(name string) error {
	if name == "" || len(name) > maxContextNameBytes || !contextNamePattern.MatchString(name) {
		return newError(CodeInvalidInput, nil,
			"context name must match ^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$ and be at most %d characters", maxContextNameBytes)
	}
	return nil
}

type shapeKind int

const (
	kindString shapeKind = iota
	kindStringOrDate
	kindScalar
	kindBool
	kindMapping
	kindSequence
)

// shape describes the YAML type of a known field. Fields absent from a
// mapping shape are unknown extensions: they are preserved and never checked.
type shape struct {
	kind     shapeKind
	fields   map[string]shape
	required []string
	elem     *shape
}

func str() shape       { return shape{kind: kindString} }
func boolean() shape   { return shape{kind: kindBool} }
func dateOrStr() shape { return shape{kind: kindStringOrDate} }
func scalar() shape    { return shape{kind: kindScalar} }

func seqOf(elem shape) shape { return shape{kind: kindSequence, elem: &elem} }
func strs() shape            { return seqOf(str()) }
func scalars() shape         { return seqOf(scalar()) }

func mapping(fields map[string]shape, required ...string) shape {
	return shape{kind: kindMapping, fields: fields, required: required}
}

// The shapes below mirror the embedded scaffold templates; they check the type
// of known fields only and invent no semantic schema.
var (
	systemContextShape = mapping(map[string]shape{
		"name": str(), "description": str(),
		"actors": seqOf(mapping(map[string]shape{
			"name": str(), "type": str(), "description": str(),
			"interactions": seqOf(mapping(map[string]shape{
				"target": str(), "protocol": str(), "description": str(),
			})),
		})),
	}, "name", "description", "actors")

	containersShape = mapping(map[string]shape{
		"containers": seqOf(mapping(map[string]shape{
			"name": str(), "technology": str(), "description": str(), "bounded_context": str(),
			"ports": scalars(), "depends_on": strs(),
		})),
	}, "containers")

	technologyDecisionsShape = mapping(map[string]shape{
		"decisions": seqOf(mapping(map[string]shape{
			"id": str(), "title": str(), "status": str(), "date": dateOrStr(),
			"context": str(), "decision": str(), "alternatives": strs(), "consequences": strs(),
		})),
	}, "decisions")

	qualityAttributesShape = mapping(map[string]shape{
		"attributes": seqOf(mapping(map[string]shape{
			"name": str(), "description": str(), "target": str(), "priority": str(), "rationale": str(),
		})),
	}, "attributes")

	constraintsShape = mapping(map[string]shape{
		"constraints": seqOf(mapping(map[string]shape{
			"name": str(), "type": str(), "description": str(), "impact": str(),
		})),
	}, "constraints")

	glossaryShape = mapping(map[string]shape{
		"terms": seqOf(mapping(map[string]shape{"term": str(), "meaning": str()})),
	}, "terms")

	contextShape = mapping(map[string]shape{
		"name":             str(),
		"responsibilities": strs(),
		"ubiquitous_language": seqOf(mapping(map[string]shape{
			"term": str(), "meaning": str(),
		})),
		"interfaces": seqOf(mapping(map[string]shape{
			"with": str(), "protocol": str(), "contract": str(), "direction": str(),
		})),
		"dependencies": mapping(map[string]shape{"depends_on": strs(), "depended_by": strs()}),
		"status": mapping(map[string]shape{
			"reviewed": boolean(), "fd_created": boolean(), "fd_completed": boolean(),
		}),
	}, "name", "responsibilities")
)

// validateArtifactYAML checks that content is one UTF-8 YAML mapping document
// without duplicate keys whose known fields have the shape of s. The bytes are
// never rewritten: comments and unknown extension fields stay untouched.
func validateArtifactYAML(content []byte, s shape) (*yaml.Node, error) {
	switch {
	case len(content) == 0:
		return nil, newError(CodeInvalidInput, nil, "content must not be empty")
	case len(content) > MaxArtifactBytes:
		return nil, newError(CodeInvalidInput, nil, "content exceeds 1 MiB")
	case !utf8.Valid(content):
		return nil, newError(CodeInvalidInput, nil, "content must be valid UTF-8")
	case bytes.IndexByte(content, 0) >= 0:
		return nil, newError(CodeInvalidInput, nil, "content must not contain NUL")
	}
	dec := yaml.NewDecoder(bytes.NewReader(content))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, newError(CodeInvalidInput, nil, "content has no YAML document")
		}
		return nil, newError(CodeInvalidInput, err, "content is not valid YAML")
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, newError(CodeInvalidInput, err, "content must be a single YAML document")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || resolveAlias(doc.Content[0]).Kind != yaml.MappingNode {
		return nil, newError(CodeInvalidInput, nil, "content must be a YAML mapping")
	}
	root := doc.Content[0]
	if err := checkArtifactKeys(root, 0, map[*yaml.Node]bool{}); err != nil {
		return nil, err
	}
	budget := maxShapeVisits
	if err := checkShape(root, s, "", &budget); err != nil {
		return nil, err
	}
	return root, nil
}

func resolveAlias(n *yaml.Node) *yaml.Node {
	for i := 0; n.Kind == yaml.AliasNode && n.Alias != nil && i < 64; i++ {
		n = n.Alias
	}
	return n
}

// checkArtifactKeys rejects non-scalar and repeated keys in every mapping at
// any depth. Anchors are visited once, so alias cycles terminate.
func checkArtifactKeys(n *yaml.Node, depth int, seenNode map[*yaml.Node]bool) error {
	if depth > maxYAMLDepth {
		return newError(CodeInvalidInput, nil, "content nesting is too deep")
	}
	if n.Kind == yaml.AliasNode {
		if n.Alias == nil {
			return newError(CodeInvalidInput, nil, "content alias has no anchor")
		}
		n = n.Alias
	}
	if seenNode[n] {
		return nil
	}
	seenNode[n] = true
	if len(seenNode) > maxYAMLNodes {
		return newError(CodeInvalidInput, nil, "content is too large")
	}
	if n.Kind == yaml.MappingNode {
		seen := make(map[string]bool, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode {
				return newError(CodeInvalidInput, nil, "content mapping keys must be scalars")
			}
			if k.ShortTag() == "!!merge" {
				return newError(CodeInvalidInput, nil, "YAML merge keys (<<) are not supported; write the fields explicitly")
			}
			if seen[k.Value] {
				return newError(CodeInvalidInput, nil, "duplicate mapping key %q", k.Value)
			}
			seen[k.Value] = true
		}
	}
	for _, c := range n.Content {
		if err := checkArtifactKeys(c, depth+1, seenNode); err != nil {
			return err
		}
	}
	return nil
}

func at(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// maxShapeVisits bounds the total validation work, counting every alias
// occurrence and every mapping key scanned, so shared anchors cannot multiply into quadratic traversal.
const maxShapeVisits = 100_000

func checkShape(n *yaml.Node, s shape, path string, budget *int) error {
	if *budget--; *budget < 0 {
		return newError(CodeInvalidInput, nil, "content expands to too many validated values (alias reuse limit exceeded)")
	}
	n = resolveAlias(n)
	bad := func(want string) error {
		where := path
		if where == "" {
			where = "content"
		}
		return newError(CodeInvalidInput, nil, "%s must be %s", where, want)
	}
	switch s.kind {
	case kindString:
		if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!str" {
			return bad("a string")
		}
	case kindStringOrDate:
		if n.Kind != yaml.ScalarNode || (n.ShortTag() != "!!str" && n.ShortTag() != "!!timestamp") {
			return bad("a string or a date")
		}
	case kindScalar:
		if n.Kind != yaml.ScalarNode || n.ShortTag() == "!!null" {
			return bad("a non-null scalar")
		}
	case kindBool:
		if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!bool" {
			return bad("a boolean")
		}
	case kindSequence:
		if n.Kind != yaml.SequenceNode {
			return bad("a sequence")
		}
		for i, c := range n.Content {
			if err := checkShape(c, *s.elem, fmt.Sprintf("%s[%d]", path, i), budget); err != nil {
				return err
			}
		}
	case kindMapping:
		if n.Kind != yaml.MappingNode {
			return bad("a mapping")
		}
		// Every key scan is charged: required lookups scan the mapping once each,
		// and the field loop visits every key (known or unknown extension).
		if *budget -= (len(n.Content) / 2) * (1 + len(s.required)); *budget < 0 {
			return newError(CodeInvalidInput, nil, "content expands to too many validated values (alias reuse limit exceeded)")
		}
		for _, key := range s.required {
			if mappingGet(n, key) == nil {
				return newError(CodeInvalidInput, nil, "required field %s is missing", at(path, key))
			}
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			field, known := s.fields[n.Content[i].Value]
			if !known {
				continue
			}
			if err := checkShape(n.Content[i+1], field, at(path, n.Content[i].Value), budget); err != nil {
				return err
			}
		}
	}
	return nil
}

// contextNameMatches verifies the known name field equals the requested name.
func contextNameMatches(root *yaml.Node, name string) error {
	n := mappingGet(resolveAlias(root), "name")
	if n == nil || resolveAlias(n).Value != name {
		return newError(CodeInvalidInput, nil, "name must equal the requested context name %q", name)
	}
	return nil
}
