package archive

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/forgia-labs/forgia/internal/contract"
	"github.com/forgia-labs/forgia/internal/vault"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

// archiveSchemaFiles maps a schema const to its file name.
var archiveSchemaFiles = map[string]string{
	SchemaCatalogItem:  "catalog-item.schema.json",
	SchemaPackIndex:    "pack-index.schema.json",
	SchemaReleaseIndex: "release-index.schema.json",
	SchemaJournal:      "journal.schema.json",
}

// Schemas holds the compiled archive schemas with their own validator (same
// library and issue mapping as contract.Validator, document cap 2 MiB:
// decision 3). It is immutable and safe for concurrent use.
type Schemas struct {
	schemas map[string]*jsonschema.Schema
	printer *message.Printer
	limit   int
}

type offlineLoader struct{}

func (offlineLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("schema resource %q is not part of the embedded schema set", url)
}

// NewSchemas compiles the four archive schemas found in fsys (every
// *.schema.json at the root is registered, offline).
func NewSchemas(fsys fs.FS) (*Schemas, error) { return newSchemas(fsys, archiveSchemaFiles) }

func newSchemas(fsys fs.FS, files map[string]string) (*Schemas, error) {
	names, err := fs.Glob(fsys, "*.schema.json")
	if err != nil {
		return nil, fmt.Errorf("list schemas: %w", err)
	}
	sort.Strings(names)
	c := jsonschema.NewCompiler()
	c.UseLoader(offlineLoader{})
	c.DefaultDraft(jsonschema.Draft2020)
	ids := map[string]string{}
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("read schema %s: %w", name, err)
		}
		v, err := contract.ParseStrict(raw)
		if err != nil {
			return nil, fmt.Errorf("parse schema %s: %w", name, err)
		}
		idv := v.Get("$id")
		if idv == nil || idv.Kind != contract.KindString {
			return nil, fmt.Errorf("schema %s has no $id", name)
		}
		if idv.Str != contract.SchemaIDPrefix+name {
			return nil, fmt.Errorf("schema %s: $id %q does not match its file name under the schema prefix", name, idv.Str)
		}
		if err := c.AddResource(idv.Str, toAny(v)); err != nil {
			return nil, fmt.Errorf("register schema %s: %w", name, err)
		}
		ids[name] = idv.Str
	}
	sc := &Schemas{schemas: map[string]*jsonschema.Schema{}, printer: message.NewPrinter(language.English), limit: maxStoredDoc}
	for schemaConst, file := range files {
		id, ok := ids[file]
		if !ok {
			return nil, fmt.Errorf("schema file %s is missing", file)
		}
		s, err := c.Compile(id)
		if err != nil {
			return nil, fmt.Errorf("compile %s: %w", file, err)
		}
		sc.schemas[schemaConst] = s
	}
	return sc, nil
}

func toAny(v *contract.Value) any {
	switch v.Kind {
	case contract.KindObject:
		m := make(map[string]any, len(v.Members))
		for _, mem := range v.Members {
			m[mem.Key] = toAny(mem.Val)
		}
		return m
	case contract.KindArray:
		a := make([]any, len(v.Items))
		for i, it := range v.Items {
			a[i] = toAny(it)
		}
		return a
	case contract.KindString:
		return v.Str
	case contract.KindInt:
		return json.Number(strconv.FormatInt(v.Int, 10))
	case contract.KindBool:
		return v.Bool
	}
	return nil
}

// Validate checks doc against one of the four archive schemas: size cap
// (2 MiB, document_too_large), ParseStrict (json_invalid), the schema member
// (unsupported_format), structure, then string_too_long. Deterministic; reads
// and writes nothing.
func (sc *Schemas) Validate(schema string, doc []byte) []contract.Issue {
	sch, ok := sc.schemas[schema]
	if !ok {
		return []contract.Issue{issue("unsupported_format", "", fmt.Sprintf("unknown schema %q requested", schema), "")}
	}
	if len(doc) > sc.limit {
		return []contract.Issue{issue("document_too_large", "", fmt.Sprintf("document exceeds the %d byte limit", sc.limit), "")}
	}
	tree, err := contract.ParseStrict(doc)
	if err != nil {
		var pe *contract.ParseError
		if errors.As(err, &pe) {
			return []contract.Issue{issue("json_invalid", "", pe.Error(), "")}
		}
		return []contract.Issue{issue("json_invalid", "", err.Error(), "")}
	}
	if sv := tree.Get("schema"); sv != nil && (sv.Kind != contract.KindString || sv.Str != schema) {
		is := issue("unsupported_format", "", fmt.Sprintf("unsupported schema value, expected %q", schema), "")
		is.Pointer = "/schema"
		return []contract.Issue{is}
	}
	var issues []contract.Issue
	if verr := sch.Validate(toAny(tree)); verr != nil {
		var ve *jsonschema.ValidationError
		if errors.As(verr, &ve) {
			issues = sc.mapErrors(ve)
		} else {
			issues = []contract.Issue{issue("schema", "", verr.Error(), "")}
		}
	}
	return append(issues, contract.StringLengthIssues(tree)...)
}

func pointerEscape(tok string) string {
	tok = strings.ReplaceAll(tok, "~", "~0")
	return strings.ReplaceAll(tok, "/", "~1")
}

func sortByPointer(is []contract.Issue) {
	sort.SliceStable(is, func(a, b int) bool {
		if is[a].Pointer != is[b].Pointer {
			return is[a].Pointer < is[b].Pointer
		}
		return is[a].Message < is[b].Message
	})
}

func (sc *Schemas) mapErrors(root *jsonschema.ValidationError) []contract.Issue {
	seen := map[[2]string]bool{}
	var out []contract.Issue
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
		msg := sc.message(e.ErrorKind)
		key := [2]string{sb.String(), msg}
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, contract.Issue{Rule: "schema", Severity: contract.SeverityError, Pointer: sb.String(), Message: msg})
	}
	walk(root)
	sortByPointer(out)
	if len(out) > contract.MaxIssues {
		omitted := len(out) - (contract.MaxIssues - 1)
		out = append(out[:contract.MaxIssues-1], contract.Issue{Rule: "schema_truncated", Severity: contract.SeverityError,
			Message: fmt.Sprintf("%d further issues omitted", omitted)})
	}
	return out
}

const maxMessageBytes = 512

func (sc *Schemas) message(k jsonschema.ErrorKind) string {
	var msg string
	if p, ok := k.(*kind.Pattern); ok {
		msg = sc.printer.Sprintf("value does not match pattern '%s'", p.Want)
	} else {
		msg = k.LocalizedString(sc.printer)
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

// validate runs Validate and converts error issues into one error carrying
// the first issue's rule (schema rules map to rule "schema").
func (sc *Schemas) check(schema, rel string, doc []byte, rule string) error {
	if sc == nil {
		return invalid("the kit has no archive schemas")
	}
	is := sc.Validate(schema, doc)
	if !contract.HasErrors(is) {
		return nil
	}
	for i := range is {
		is[i].Path = rel
	}
	r := rule
	if is[0].Rule != "schema" && is[0].Rule != "schema_truncated" {
		r = is[0].Rule
	}
	e := errf(vault.CodeConflict, r, "%s does not satisfy %s: %s %s", rel, schema, is[0].Pointer, is[0].Message)
	e.Issues = is
	return e
}
