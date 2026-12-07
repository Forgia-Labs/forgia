package contract

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

// ValueKind is the JSON type of a Value.
type ValueKind int

// JSON value kinds. Numbers are always integers.
const (
	KindObject ValueKind = iota + 1
	KindArray
	KindString
	KindInt
	KindBool
	KindNull
)

// maxSafeInt is 2^53-1, the largest integer every JSON implementation reads
// exactly.
const maxSafeInt = 1<<53 - 1

// Member is one object member in document order.
type Member struct {
	Key string
	Val *Value
}

// Value is a node of the ordered JSON tree produced by ParseStrict. Members
// keep document order; Canonical sorts them.
type Value struct {
	Kind    ValueKind
	Members []Member // KindObject
	Items   []*Value // KindArray
	Str     string   // KindString
	Int     int64    // KindInt
	Bool    bool     // KindBool
}

// Get returns the member named key of an object, or nil.
func (v *Value) Get(key string) *Value {
	if v == nil || v.Kind != KindObject {
		return nil
	}
	for _, m := range v.Members {
		if m.Key == key {
			return m.Val
		}
	}
	return nil
}

// Set replaces the member key of an object, or appends it.
func (v *Value) Set(key string, val *Value) {
	for i := range v.Members {
		if v.Members[i].Key == key {
			v.Members[i].Val = val
			return
		}
	}
	v.Members = append(v.Members, Member{key, val})
}

// ParseError is the failure of ParseStrict. Code is one of: empty, bom,
// invalid_utf8, nul, lone_surrogate, depth, trailing_data, duplicate_key,
// number_not_integer, number_out_of_range, not_object, syntax.
type ParseError struct {
	Code   string
	Offset int
}

// Error describes the failure without echoing document content.
func (e *ParseError) Error() string {
	return fmt.Sprintf("%s at byte %d", e.Code, e.Offset)
}

// ParseStrict parses doc, which must be one JSON object, with Forgia's own
// recursive-descent parser. It rejects a BOM, invalid UTF-8, NUL (escaped or
// raw), unpaired surrogate escapes, nesting deeper than MaxDepth, trailing
// data, duplicate member names (after unescaping) and every number that is not
// an integer in [-(2^53-1), 2^53-1] written without a fraction, exponent,
// leading zero or minus zero. The same parser serves validation and
// canonicalization. The error is a *ParseError.
func ParseStrict(doc []byte) (*Value, error) { return parseStrict(doc, MaxDepth) }

func parseStrict(doc []byte, maxDepth int) (*Value, error) {
	if len(doc) == 0 {
		return nil, &ParseError{"empty", 0}
	}
	if bytes.HasPrefix(doc, []byte("\xef\xbb\xbf")) {
		return nil, &ParseError{"bom", 0}
	}
	if !utf8.Valid(doc) {
		off := 0
		for off < len(doc) {
			r, n := utf8.DecodeRune(doc[off:])
			if r == utf8.RuneError && n <= 1 {
				break
			}
			off += n
		}
		return nil, &ParseError{"invalid_utf8", off}
	}
	p := &parser{b: doc, maxDepth: maxDepth}
	p.skipWS()
	if p.pos >= len(p.b) {
		return nil, &ParseError{"empty", p.pos}
	}
	if p.b[p.pos] != '{' {
		if p.b[p.pos] == 0 {
			return nil, &ParseError{"nul", p.pos}
		}
		return nil, &ParseError{"not_object", p.pos}
	}
	v, err := p.value(1)
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos != len(p.b) {
		return nil, &ParseError{"trailing_data", p.pos}
	}
	return v, nil
}

type parser struct {
	b        []byte
	pos      int
	maxDepth int
}

func (p *parser) skipWS() {
	for p.pos < len(p.b) {
		switch p.b[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *parser) fail(code string) error { return &ParseError{code, p.pos} }

func (p *parser) value(depth int) (*Value, error) {
	p.skipWS()
	if p.pos >= len(p.b) {
		return nil, p.fail("syntax")
	}
	switch c := p.b[p.pos]; {
	case c == '{':
		if depth > p.maxDepth {
			return nil, p.fail("depth")
		}
		return p.object(depth)
	case c == '[':
		if depth > p.maxDepth {
			return nil, p.fail("depth")
		}
		return p.array(depth)
	case c == '"':
		s, err := p.str()
		if err != nil {
			return nil, err
		}
		return &Value{Kind: KindString, Str: s}, nil
	case c == '-' || (c >= '0' && c <= '9'):
		return p.number()
	case c == 't':
		return p.literal("true", &Value{Kind: KindBool, Bool: true})
	case c == 'f':
		return p.literal("false", &Value{Kind: KindBool})
	case c == 'n':
		return p.literal("null", &Value{Kind: KindNull})
	case c == 0:
		return nil, p.fail("nul")
	}
	return nil, p.fail("syntax")
}

func (p *parser) literal(word string, v *Value) (*Value, error) {
	if !bytes.HasPrefix(p.b[p.pos:], []byte(word)) {
		return nil, p.fail("syntax")
	}
	p.pos += len(word)
	if p.pos < len(p.b) && isNameByte(p.b[p.pos]) {
		return nil, p.fail("syntax")
	}
	return v, nil
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

func (p *parser) object(depth int) (*Value, error) {
	p.pos++ // {
	v := &Value{Kind: KindObject}
	seen := map[string]bool{}
	p.skipWS()
	if p.pos < len(p.b) && p.b[p.pos] == '}' {
		p.pos++
		return v, nil
	}
	for {
		p.skipWS()
		if p.pos >= len(p.b) || p.b[p.pos] != '"' {
			if p.pos < len(p.b) && p.b[p.pos] == 0 {
				return nil, p.fail("nul")
			}
			return nil, p.fail("syntax")
		}
		keyPos := p.pos
		k, err := p.str()
		if err != nil {
			return nil, err
		}
		if seen[k] {
			return nil, &ParseError{"duplicate_key", keyPos}
		}
		seen[k] = true
		p.skipWS()
		if p.pos >= len(p.b) || p.b[p.pos] != ':' {
			return nil, p.fail("syntax")
		}
		p.pos++
		val, err := p.value(depth + 1)
		if err != nil {
			return nil, err
		}
		v.Members = append(v.Members, Member{k, val})
		p.skipWS()
		if p.pos >= len(p.b) {
			return nil, p.fail("syntax")
		}
		switch p.b[p.pos] {
		case ',':
			p.pos++
		case '}':
			p.pos++
			return v, nil
		default:
			return nil, p.fail("syntax")
		}
	}
}

func (p *parser) array(depth int) (*Value, error) {
	p.pos++ // [
	v := &Value{Kind: KindArray}
	p.skipWS()
	if p.pos < len(p.b) && p.b[p.pos] == ']' {
		p.pos++
		return v, nil
	}
	for {
		val, err := p.value(depth + 1)
		if err != nil {
			return nil, err
		}
		v.Items = append(v.Items, val)
		p.skipWS()
		if p.pos >= len(p.b) {
			return nil, p.fail("syntax")
		}
		switch p.b[p.pos] {
		case ',':
			p.pos++
		case ']':
			p.pos++
			return v, nil
		default:
			return nil, p.fail("syntax")
		}
	}
}

func (p *parser) number() (*Value, error) {
	start := p.pos
	i := p.pos
	neg := false
	if p.b[i] == '-' {
		neg = true
		i++
	}
	if i >= len(p.b) || p.b[i] < '0' || p.b[i] > '9' {
		return nil, p.fail("syntax")
	}
	digitsStart := i
	for i < len(p.b) && p.b[i] >= '0' && p.b[i] <= '9' {
		i++
	}
	digits := p.b[digitsStart:i]
	if i < len(p.b) && (p.b[i] == '.' || p.b[i] == 'e' || p.b[i] == 'E') {
		return nil, &ParseError{"number_not_integer", start}
	}
	if i < len(p.b) && isNameByte(p.b[i]) {
		return nil, &ParseError{"syntax", i}
	}
	if len(digits) > 1 && digits[0] == '0' {
		return nil, &ParseError{"number_not_integer", start}
	}
	if neg && len(digits) == 1 && digits[0] == '0' {
		return nil, &ParseError{"number_not_integer", start}
	}
	if len(digits) > 16 {
		return nil, &ParseError{"number_out_of_range", start}
	}
	n, err := strconv.ParseInt(string(digits), 10, 64)
	if err != nil || n > maxSafeInt {
		return nil, &ParseError{"number_out_of_range", start}
	}
	if neg {
		n = -n
	}
	p.pos = i
	return &Value{Kind: KindInt, Int: n}, nil
}

// str parses a string token; the cursor is on the opening quote.
func (p *parser) str() (string, error) {
	p.pos++
	var out []byte
	for {
		if p.pos >= len(p.b) {
			return "", p.fail("syntax")
		}
		c := p.b[p.pos]
		switch {
		case c == '"':
			p.pos++
			return string(out), nil
		case c == 0:
			return "", p.fail("nul")
		case c < 0x20:
			return "", p.fail("syntax")
		case c == '\\':
			p.pos++
			if p.pos >= len(p.b) {
				return "", p.fail("syntax")
			}
			e := p.b[p.pos]
			p.pos++
			switch e {
			case '"', '\\', '/':
				out = append(out, e)
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'u':
				r, err := p.unicodeEscape()
				if err != nil {
					return "", err
				}
				out = utf8.AppendRune(out, r)
			default:
				p.pos--
				return "", p.fail("syntax")
			}
		default:
			out = append(out, c)
			p.pos++
		}
	}
}

func (p *parser) hex4() (rune, bool) {
	if p.pos+4 > len(p.b) {
		return 0, false
	}
	var r rune
	for _, c := range p.b[p.pos : p.pos+4] {
		switch {
		case c >= '0' && c <= '9':
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	p.pos += 4
	return r, true
}

func (p *parser) unicodeEscape() (rune, error) {
	at := p.pos - 2
	r, ok := p.hex4()
	if !ok {
		return 0, &ParseError{"syntax", at}
	}
	switch {
	case r == 0:
		return 0, &ParseError{"nul", at}
	case r >= 0xd800 && r <= 0xdbff:
		if p.pos+1 < len(p.b) && p.b[p.pos] == '\\' && p.b[p.pos+1] == 'u' {
			save := p.pos
			p.pos += 2
			lo, ok := p.hex4()
			if ok && lo >= 0xdc00 && lo <= 0xdfff {
				return utf16.DecodeRune(r, lo), nil
			}
			p.pos = save
		}
		return 0, &ParseError{"lone_surrogate", at}
	case r >= 0xdc00 && r <= 0xdfff:
		return 0, &ParseError{"lone_surrogate", at}
	}
	return r, nil
}

// Canonical parses doc with ParseStrict and returns its RFC 8785 form
// restricted to integers: members sorted by UTF-16 code units, JCS string
// escaping, no whitespace. It has no trailing newline; Forgia stores
// Canonical(doc)+"\n".
func Canonical(doc []byte) ([]byte, error) { return CanonicalLimit(doc, MaxDepth) }

// CanonicalLimit is Canonical with an explicit depth limit (bundles use
// MaxBundleDepth).
func CanonicalLimit(doc []byte, maxDepth int) ([]byte, error) {
	v, err := parseStrict(doc, maxDepth)
	if err != nil {
		return nil, err
	}
	return v.canonical(), nil
}

// CanonicalOf marshals v with encoding/json and canonicalizes the result.
func CanonicalOf(v any) ([]byte, error) { return CanonicalOfLimit(v, MaxDepth) }

// CanonicalOfLimit is CanonicalOf with an explicit depth limit.
func CanonicalOfLimit(v any, maxDepth int) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return CanonicalLimit(raw, maxDepth)
}

// Digest returns the lowercase hex SHA-256 of Canonical(doc) (no newline).
func Digest(doc []byte) (string, error) {
	c, err := Canonical(doc)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(c)
	return hex.EncodeToString(sum[:]), nil
}

func (v *Value) canonical() []byte {
	var buf bytes.Buffer
	v.writeCanonical(&buf)
	return buf.Bytes()
}

// Serialize returns the canonical bytes of an already parsed tree.
func (v *Value) Serialize() []byte { return v.canonical() }

func (v *Value) writeCanonical(buf *bytes.Buffer) {
	switch v.Kind {
	case KindObject:
		ms := append([]Member(nil), v.Members...)
		keys := make([][]uint16, len(ms))
		for i, m := range ms {
			keys[i] = utf16.Encode([]rune(m.Key))
		}
		idx := make([]int, len(ms))
		for i := range idx {
			idx[i] = i
		}
		sort.SliceStable(idx, func(a, b int) bool { return lessUTF16(keys[idx[a]], keys[idx[b]]) })
		buf.WriteByte('{')
		for n, i := range idx {
			if n > 0 {
				buf.WriteByte(',')
			}
			writeJCSString(buf, ms[i].Key)
			buf.WriteByte(':')
			ms[i].Val.writeCanonical(buf)
		}
		buf.WriteByte('}')
	case KindArray:
		buf.WriteByte('[')
		for i, it := range v.Items {
			if i > 0 {
				buf.WriteByte(',')
			}
			it.writeCanonical(buf)
		}
		buf.WriteByte(']')
	case KindString:
		writeJCSString(buf, v.Str)
	case KindInt:
		buf.WriteString(strconv.FormatInt(v.Int, 10))
	case KindBool:
		if v.Bool {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case KindNull:
		buf.WriteString("null")
	}
}

func lessUTF16(a, b []uint16) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

func writeJCSString(buf *bytes.Buffer, s string) {
	const hexd = "0123456789abcdef"
	buf.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			buf.WriteString(`\"`)
		case c == '\\':
			buf.WriteString(`\\`)
		case c == '\b':
			buf.WriteString(`\b`)
		case c == '\t':
			buf.WriteString(`\t`)
		case c == '\n':
			buf.WriteString(`\n`)
		case c == '\f':
			buf.WriteString(`\f`)
		case c == '\r':
			buf.WriteString(`\r`)
		case c < 0x20:
			buf.WriteString(`\u00`)
			buf.WriteByte(hexd[c>>4])
			buf.WriteByte(hexd[c&0xf])
		default:
			buf.WriteByte(c)
		}
	}
	buf.WriteByte('"')
}

// Maximum nesting of a tree, the top-level object being depth 1.
func (v *Value) depth() int {
	max := 0
	switch v.Kind {
	case KindObject:
		for _, m := range v.Members {
			if d := m.Val.depth(); d > max {
				max = d
			}
		}
		return max + 1
	case KindArray:
		for _, it := range v.Items {
			if d := it.depth(); d > max {
				max = d
			}
		}
		return max + 1
	}
	return 0
}

// toAny converts the tree into the decoded form the schema library validates
// (numbers as json.Number produced from the validated tokens).
func (v *Value) toAny() any {
	switch v.Kind {
	case KindObject:
		m := make(map[string]any, len(v.Members))
		for _, mem := range v.Members {
			m[mem.Key] = mem.Val.toAny()
		}
		return m
	case KindArray:
		a := make([]any, len(v.Items))
		for i, it := range v.Items {
			a[i] = it.toAny()
		}
		return a
	case KindString:
		return v.Str
	case KindInt:
		return json.Number(strconv.FormatInt(v.Int, 10))
	case KindBool:
		return v.Bool
	}
	return nil
}
