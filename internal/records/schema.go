package records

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

// Schemas holds the compiled record schemas (one record schema and one payload
// schema per kind). It is immutable after NewSchemas and safe for concurrent
// use. It uses the same library and issue mapping as contract.Validator
// (SDD-004 decision 13: contract.Validator compiles only the four contract
// schemas, so the five record schemas are compiled here, offline).
type Schemas struct {
	record  map[Kind]*jsonschema.Schema
	payload map[Kind]*jsonschema.Schema
	printer *message.Printer
}

type offlineLoader struct{}

func (offlineLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("schema resource %q is not part of the embedded schema set", url)
}

// NewSchemas compiles the record schemas found in schemas (every
// *.schema.json at the root is registered, so common.schema.json resolves the
// actor definition offline; nothing is read from the network or the disk).
func NewSchemas(schemas fs.FS) (*Schemas, error) {
	names, err := fs.Glob(schemas, "*.schema.json")
	if err != nil {
		return nil, fmt.Errorf("list schemas: %w", err)
	}
	sort.Strings(names)
	c := jsonschema.NewCompiler()
	c.UseLoader(offlineLoader{})
	c.DefaultDraft(jsonschema.Draft2020)
	ids := map[string]string{}
	for _, name := range names {
		raw, err := fs.ReadFile(schemas, name)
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
	s := &Schemas{record: map[Kind]*jsonschema.Schema{}, payload: map[Kind]*jsonschema.Schema{}, printer: message.NewPrinter(language.English)}
	for _, k := range Kinds {
		id, ok := ids[k.SchemaFile()]
		if !ok {
			return nil, fmt.Errorf("schema file %s is missing", k.SchemaFile())
		}
		if s.record[k], err = c.Compile(id); err != nil {
			return nil, fmt.Errorf("compile %s: %w", k.SchemaFile(), err)
		}
		if s.payload[k], err = c.Compile(id + "#/$defs/payload"); err != nil {
			return nil, fmt.Errorf("compile payload of %s: %w", k.SchemaFile(), err)
		}
	}
	return s, nil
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

// parseDoc parses doc with contract.ParseStrict and returns the tree; failures
// are one json_invalid issue (never echoing content).
func parseDoc(doc []byte, limit int) (*contract.Value, []contract.Issue) {
	if len(doc) > limit {
		return nil, []contract.Issue{issue(RuleDocumentTooLarge, "", "", fmt.Sprintf("document exceeds the %d byte limit", limit), "")}
	}
	tree, err := contract.ParseStrict(doc)
	if err != nil {
		var pe *contract.ParseError
		if errors.As(err, &pe) {
			return nil, []contract.Issue{issue("json_invalid", "", "", pe.Error(), "")}
		}
		return nil, []contract.Issue{issue("json_invalid", "", "", err.Error(), "")}
	}
	return tree, nil
}

// ValidatePayload validates a payload tree against the payload schema of kind:
// structure first, then the byte-length rule string_too_long. Pointers are
// relative to the payload. Output is sorted and deterministic.
func (s *Schemas) ValidatePayload(k Kind, tree *contract.Value) []contract.Issue {
	sch, ok := s.payload[k]
	if !ok {
		return []contract.Issue{issue("unsupported_format", "", "", fmt.Sprintf("unknown record kind %q", string(k)), "")}
	}
	return s.run(sch, tree)
}

// ValidateRecord validates a stored record (the whole envelope) of kind k.
func (s *Schemas) ValidateRecord(k Kind, doc []byte) []contract.Issue {
	sch, ok := s.record[k]
	if !ok {
		return []contract.Issue{issue("unsupported_format", "", "", fmt.Sprintf("unknown record kind %q", string(k)), "")}
	}
	tree, is := parseDoc(doc, MaxRecordBytes)
	if is != nil {
		return is
	}
	if sv := tree.Get("schema"); sv != nil && (sv.Kind != contract.KindString || sv.Str != k.Schema()) {
		return []contract.Issue{issue("unsupported_format", "", "/schema", fmt.Sprintf("unsupported schema value, expected %q", k.Schema()), "")}
	}
	return s.run(sch, tree)
}

func (s *Schemas) run(sch *jsonschema.Schema, tree *contract.Value) []contract.Issue {
	var issues []contract.Issue
	if verr := sch.Validate(toAny(tree)); verr != nil {
		var ve *jsonschema.ValidationError
		if errors.As(verr, &ve) {
			issues = s.mapErrors(ve)
		} else {
			issues = []contract.Issue{issue("schema", "", "", verr.Error(), "")}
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

// mapErrors is the issue mapping of contract.Validator: leaves of the error
// tree, deduplicated on (pointer, message), sorted, truncated to
// contract.MaxIssues with a final schema_truncated issue.
func (s *Schemas) mapErrors(root *jsonschema.ValidationError) []contract.Issue {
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
		msg := s.message(e.ErrorKind)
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

func (s *Schemas) message(k jsonschema.ErrorKind) string {
	var msg string
	if p, ok := k.(*kind.Pattern); ok {
		msg = s.printer.Sprintf("value does not match pattern '%s'", p.Want)
	} else {
		msg = k.LocalizedString(s.printer)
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

// payloadError converts payload schema issues into the invalid_input error:
// the message names the first three JSON Pointers.
func payloadError(is []contract.Issue) error {
	if len(is) == 0 {
		return nil
	}
	var ptrs []string
	for i, x := range is {
		if i == 3 {
			break
		}
		p := x.Pointer
		if p == "" {
			p = "(document)"
		}
		ptrs = append(ptrs, p)
	}
	rule := RuleRecordSchema
	for _, x := range is {
		if x.Rule == RuleStringTooLong || x.Rule == "json_invalid" || x.Rule == RuleDocumentTooLarge {
			rule = x.Rule
			break
		}
	}
	msg := "the payload does not satisfy the record schema: " + strings.Join(ptrs, ", ")
	if len(is) > 3 {
		msg += fmt.Sprintf(" (+%d more)", len(is)-3)
	}
	out := append([]contract.Issue{issue(rule, "", "", msg, "fix the payload fields named by the pointers")}, is...)
	return &IssueError{Code: vault.CodeInvalidInput, Details: out}
}
