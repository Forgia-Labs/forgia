package contract

import (
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// Validator holds the compiled v1 schemas. It is immutable after
// NewValidator and safe for concurrent use.
type Validator struct {
	schemas map[string]*jsonschema.Schema // by schema const value
	printer *message.Printer
}

// schemaFiles maps a schema const to its file name.
var schemaFiles = map[string]string{
	SchemaFD:        "fd.schema.json",
	SchemaSDD:       "sdd.schema.json",
	SchemaLifecycle: "lifecycle.schema.json",
	SchemaBundle:    "bundle.schema.json",
}

// offlineLoader refuses every load: all schemas must be registered with
// AddResource, so no reference can reach the network or the disk.
type offlineLoader struct{ onLoad func(url string) }

func (l offlineLoader) Load(url string) (any, error) {
	if l.onLoad != nil {
		l.onLoad(url)
	}
	return nil, fmt.Errorf("schema resource %q is not part of the embedded schema set", url)
}

// NewValidator compiles the schemas found in schemas (every *.schema.json at
// the root). Each file is parsed with ParseStrict, must carry an $id under
// SchemaIDPrefix whose last segment is the file name, and is registered with
// AddResource. A loader that always fails is installed, so a reference that
// is not in the set fails here and nothing is read from the network or the
// disk. Draft 2020-12 is the default draft; format assertion stays off.
func NewValidator(schemas fs.FS) (*Validator, error) { return newValidator(schemas, nil) }

func newValidator(schemas fs.FS, onLoad func(url string)) (*Validator, error) {
	names, err := fs.Glob(schemas, "*.schema.json")
	if err != nil {
		return nil, fmt.Errorf("list schemas: %w", err)
	}
	sort.Strings(names)
	c := jsonschema.NewCompiler()
	c.UseLoader(offlineLoader{onLoad: onLoad})
	c.DefaultDraft(jsonschema.Draft2020)
	ids := map[string]string{} // file name -> id
	for _, name := range names {
		raw, err := fs.ReadFile(schemas, name)
		if err != nil {
			return nil, fmt.Errorf("read schema %s: %w", name, err)
		}
		v, err := parseStrict(raw, MaxDepth)
		if err != nil {
			return nil, fmt.Errorf("parse schema %s: %w", name, err)
		}
		idv := v.Get("$id")
		if idv == nil || idv.Kind != KindString {
			return nil, fmt.Errorf("schema %s has no $id", name)
		}
		id := idv.Str
		if !strings.HasPrefix(id, SchemaIDPrefix) || id != SchemaIDPrefix+name {
			return nil, fmt.Errorf("schema %s: $id %q does not match its file name under the schema prefix", name, id)
		}
		if err := c.AddResource(id, v.toAny()); err != nil {
			return nil, fmt.Errorf("register schema %s: %w", name, err)
		}
		ids[name] = id
	}
	val := &Validator{schemas: map[string]*jsonschema.Schema{}, printer: message.NewPrinter(language.English)}
	for schemaConst, file := range schemaFiles {
		id, ok := ids[file]
		if !ok {
			return nil, fmt.Errorf("schema file %s is missing", file)
		}
		s, err := c.Compile(id)
		if err != nil {
			return nil, fmt.Errorf("compile %s: %w", file, err)
		}
		val.schemas[schemaConst] = s
	}
	return val, nil
}

// limitsFor returns the byte and depth caps applied to a schema.
func limitsFor(schema string) (bytes, depth int) {
	if schema == SchemaBundle {
		return MaxBundleBytes, MaxBundleDepth
	}
	return MaxContractBytes, MaxDepth
}

// Validate checks doc against one of the four schemas (SchemaFD, SchemaSDD,
// SchemaLifecycle, SchemaBundle). The steps: size cap (MaxContractBytes, or
// MaxBundleBytes for a bundle), ParseStrict (a failure is one json_invalid
// issue whose message starts with the parse error code), a check that the
// schema member names the requested schema (otherwise a single
// unsupported_format issue), structural validation, then the byte-length rule
// string_too_long. Schema issues are the leaves of the library's error tree,
// deduplicated on (pointer, message), sorted by pointer then message and
// truncated to MaxIssues with a final schema_truncated issue. Output is
// deterministic. Messages never echo document content beyond the offending
// pointer. Validate reads nothing and writes nothing.
func (v *Validator) Validate(schema string, doc []byte) []Issue {
	if _, ok := v.schemas[schema]; !ok {
		return []Issue{{Rule: "unsupported_format", Severity: SeverityError, Message: fmt.Sprintf("unknown schema %q requested", schema)}}
	}
	maxBytes, maxDepth := limitsFor(schema)
	if len(doc) > maxBytes {
		return []Issue{{Rule: "document_too_large", Severity: SeverityError,
			Message: fmt.Sprintf("document exceeds the %d byte limit", maxBytes)}}
	}
	tree, err := parseStrict(doc, maxDepth)
	if err != nil {
		var pe *ParseError
		if errors.As(err, &pe) {
			return []Issue{{Rule: "json_invalid", Severity: SeverityError, Message: pe.Error()}}
		}
		return []Issue{{Rule: "json_invalid", Severity: SeverityError, Message: err.Error()}}
	}
	return v.ValidateTree(schema, tree)
}

// ValidateTree is Validate for an already parsed tree (the caller applied the
// size cap and parsed with the limits of the schema).
func (v *Validator) ValidateTree(schema string, tree *Value) []Issue {
	sch, ok := v.schemas[schema]
	if !ok {
		return []Issue{{Rule: "unsupported_format", Severity: SeverityError, Message: fmt.Sprintf("unknown schema %q requested", schema)}}
	}
	if sv := tree.Get("schema"); sv != nil && (sv.Kind != KindString || sv.Str != schema) {
		return []Issue{{Rule: "unsupported_format", Severity: SeverityError, Pointer: "/schema",
			Message: fmt.Sprintf("unsupported schema value, expected %q", schema)}}
	}
	var issues []Issue
	if verr := sch.Validate(tree.toAny()); verr != nil {
		var ve *jsonschema.ValidationError
		if errors.As(verr, &ve) {
			issues = v.mapErrors(ve)
		} else {
			issues = []Issue{{Rule: "schema", Severity: SeverityError, Message: verr.Error()}}
		}
	}
	if schema == SchemaBundle {
		if c := tree.Get("contract"); c != nil && c.Kind == KindObject {
			if len(c.canonical()) > MaxContractBytes {
				issues = append(issues, Issue{Rule: "document_too_large", Severity: SeverityError, Pointer: "/contract",
					Message: fmt.Sprintf("embedded contract exceeds the %d byte limit", MaxContractBytes)})
			}
			if c.depth() > MaxDepth {
				issues = append(issues, Issue{Rule: "schema", Severity: SeverityError, Pointer: "/contract",
					Message: fmt.Sprintf("embedded contract nesting exceeds depth %d", MaxDepth)})
			}
		}
	}
	return append(issues, StringLengthIssues(tree)...)
}

// StringLengthIssues applies the string_too_long rule: any string value or
// member name longer than MaxStringBytes bytes. Results are sorted by pointer.
func StringLengthIssues(tree *Value) []Issue {
	var out []Issue
	var walk func(n *Value, ptr string)
	walk = func(n *Value, ptr string) {
		switch n.Kind {
		case KindObject:
			for _, m := range n.Members {
				p := ptr + "/" + pointerEscape(m.Key)
				if len(m.Key) > MaxStringBytes {
					out = append(out, Issue{Rule: "string_too_long", Severity: SeverityError, Pointer: p,
						Message: fmt.Sprintf("member name exceeds %d bytes", MaxStringBytes)})
				}
				walk(m.Val, p)
			}
		case KindArray:
			for i, it := range n.Items {
				walk(it, fmt.Sprintf("%s/%d", ptr, i))
			}
		case KindString:
			if len(n.Str) > MaxStringBytes {
				out = append(out, Issue{Rule: "string_too_long", Severity: SeverityError, Pointer: ptr,
					Message: fmt.Sprintf("string exceeds %d bytes", MaxStringBytes)})
			}
		}
	}
	walk(tree, "")
	sortIssues(out)
	return out
}

func sortIssues(is []Issue) {
	sort.SliceStable(is, func(a, b int) bool {
		if is[a].Pointer != is[b].Pointer {
			return is[a].Pointer < is[b].Pointer
		}
		return is[a].Message < is[b].Message
	})
}

func pointerEscape(tok string) string {
	tok = strings.ReplaceAll(tok, "~", "~0")
	return strings.ReplaceAll(tok, "/", "~1")
}

// mapErrors turns the error tree into sorted, deduplicated, truncated issues.
func (v *Validator) mapErrors(root *jsonschema.ValidationError) []Issue {
	seen := map[[2]string]bool{}
	var out []Issue
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) > 0 {
			for _, c := range e.Causes {
				walk(c)
			}
			return
		}
		var sb strings.Builder
		for _, tok := range e.InstanceLocation {
			sb.WriteByte('/')
			sb.WriteString(pointerEscape(tok))
		}
		msg := v.message(e.ErrorKind)
		key := [2]string{sb.String(), msg}
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, Issue{Rule: "schema", Severity: SeverityError, Pointer: sb.String(), Message: msg})
	}
	walk(root)
	sortIssues(out)
	if len(out) > MaxIssues {
		omitted := len(out) - (MaxIssues - 1)
		out = append(out[:MaxIssues-1], Issue{Rule: "schema_truncated", Severity: SeverityError,
			Message: fmt.Sprintf("%d further issues omitted", omitted)})
	}
	return out
}

// maxMessageBytes bounds one schema issue message.
const maxMessageBytes = 512

// message renders an error kind. The library's pattern message echoes the
// offending value, which is document content; Forgia states the pattern only.
// Every message is bounded (member names in "additional properties" messages
// are client-controlled).
func (v *Validator) message(k jsonschema.ErrorKind) string {
	var msg string
	if p, ok := k.(*kind.Pattern); ok {
		msg = v.printer.Sprintf("value does not match pattern '%s'", p.Want)
	} else {
		msg = k.LocalizedString(v.printer)
	}
	if len(msg) > maxMessageBytes {
		cut := maxMessageBytes
		for cut > 0 && !utf8.RuneStart(msg[cut]) {
			cut--
		}
		msg = msg[:cut] + "..."
	}
	return msg
}
