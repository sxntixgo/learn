package adminbadges

// The YAML side of GET /admin/badges/:badgeSlug/export. Node runs the badge
// through `stringify` from the yaml npm package (block style, indent 2);
// Postgres jsonb text is the source of key order on BOTH servers, so Go must
// parse that text preserving order — encoding/json into a map would sort keys
// alphabetically and emit `count:` before `type:`, which the contract suite
// pins (e2e-api/admin-content.test.ts asserts the exact exported lines).

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// yobj is an order-preserving JSON object: exactly what jsonb hands out and
// what stringify walks. Values are nil, bool, float64, string, yobj or []any.
type yobj []ykvp

type ykvp struct {
	key string
	val any
}

// parseOrdered decodes a JSON document keeping object key order (a json.Number
// becomes its float64 value — JS JSON.parse gives doubles and the yaml package
// prints String() of them).
func parseOrdered(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		return nil, err
	}
	if err := dec.Decode(new(any)); err != io.EOF { // trailing garbage must fail like JSON.parse's
		if err == nil {
			return nil, fmt.Errorf("unexpected data after JSON value")
		}
		return nil, err
	}
	return v, nil
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return decodeToken(dec, tok)
}

func decodeToken(dec *json.Decoder, tok json.Token) (any, error) {
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			obj := yobj{}
			for dec.More() {
				kt, err := dec.Token() // the key string
				if err != nil {
					return nil, err
				}
				key, ok := kt.(string)
				if !ok {
					return nil, fmt.Errorf("expected object key, got %v", kt)
				}
				val, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				obj = append(obj, ykvp{key: key, val: val})
			}
			if _, err := dec.Token(); err != nil { // consume '}'
				return nil, err
			}
			return obj, nil
		case '[':
			arr := []any{}
			for dec.More() {
				val, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, val)
			}
			if _, err := dec.Token(); err != nil { // consume ']'
				return nil, err
			}
			return arr, nil
		}
		return nil, fmt.Errorf("unexpected delimiter %v", t)
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			// JSON.parse maps an out-of-double literal to ±Infinity, which the
			// yaml package prints as .inf/-.inf. The schema's bounds (integer
			// counts, finite numbers) keep a validated badge far from this.
			if strings.HasPrefix(t.String(), "-") {
				return math.Inf(-1), nil
			}
			return math.Inf(1), nil
		}
		return f, nil
	default: // nil, bool, string arrive unchanged
		return t, nil
	}
}

// emitYAML serialises a value the way stringify(v) with defaults does: block
// style, indent 2 (indentSeq true — nested sequences are indented under their
// key), trailing newline.
func emitYAML(v any) string {
	var b strings.Builder
	writeNode(&b, v, 0)
	return b.String()
}

func writeNode(b *strings.Builder, v any, indent int) {
	switch t := collectionVal(v); t.kind {
	case kindObj:
		for _, kv := range t.obj {
			b.WriteString(strings.Repeat(" ", indent))
			b.WriteString(yamlKey(kv.key))
			b.WriteByte(':')
			writeValue(b, kv.val, indent)
		}
	case kindArr:
		for _, item := range t.arr {
			b.WriteString(strings.Repeat(" ", indent))
			switch it := collectionVal(item); it.kind {
			case kindObj:
				if len(it.obj) == 0 {
					b.WriteString(" {}\n")
					continue
				}
				var inner strings.Builder
				writeNode(&inner, item, indent+2)
				lines := strings.Split(strings.TrimSuffix(inner.String(), "\n"), "\n")
				b.WriteString("- ")
				b.WriteString(strings.TrimPrefix(lines[0], strings.Repeat(" ", indent+2)))
				b.WriteByte('\n')
				for _, l := range lines[1:] {
					b.WriteString(l)
					b.WriteByte('\n')
				}
			case kindArr:
				if len(it.arr) == 0 {
					b.WriteString(" []\n")
					continue
				}
				var inner strings.Builder
				writeNode(&inner, item, indent+2)
				lines := strings.Split(strings.TrimSuffix(inner.String(), "\n"), "\n")
				b.WriteString("- ")
				b.WriteString(strings.TrimPrefix(lines[0], strings.Repeat(" ", indent+2)))
				b.WriteByte('\n')
				for _, l := range lines[1:] {
					b.WriteString(l)
					b.WriteByte('\n')
				}
			default:
				b.WriteString("- ")
				b.WriteString(scalarString(item))
				b.WriteByte('\n')
			}
		}
	default: // a scalar at node position (only reachable as a document root)
		b.WriteString(scalarString(v))
		b.WriteByte('\n')
	}
}

func writeValue(b *strings.Builder, val any, indent int) {
	switch t := collectionVal(val); t.kind {
	case kindObj:
		if len(t.obj) == 0 {
			b.WriteString(" {}\n")
			return
		}
		b.WriteByte('\n')
		writeNode(b, val, indent+2)
	case kindArr:
		if len(t.arr) == 0 {
			b.WriteString(" []\n")
			return
		}
		b.WriteByte('\n')
		writeNode(b, val, indent+2) // stringify's default is indentSeq: true
	default:
		b.WriteByte(' ')
		b.WriteString(scalarString(val))
		b.WriteByte('\n')
	}
}

type collKind int

const (
	kindScalar collKind = iota
	kindObj
	kindArr
)

type collection struct {
	kind collKind
	obj  yobj
	arr  []any
}

func collectionVal(v any) collection {
	switch t := v.(type) {
	case yobj:
		return collection{kind: kindObj, obj: t}
	case []any:
		return collection{kind: kindArr, arr: t}
	}
	return collection{kind: kindScalar}
}

func scalarString(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(t)
	case float64:
		return numJS(t)
	case string:
		return yamlQuote(t)
	}
	return fmt.Sprint(v) // unreachable for parsed JSON
}

// numJS is JS String(n) for the magnitudes this payload can hold: no exponent
// form below 1e21, integers without a fraction.
func numJS(f float64) string {
	if math.IsNaN(f) {
		return ".nan"
	}
	if math.IsInf(f, 1) {
		return ".inf"
	}
	if math.IsInf(f, -1) {
		return "-.inf"
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func yamlKey(k string) string { return yamlQuote(k) }

var numLike = regexp.MustCompile(`^[-+]?(\d+(\.\d*)?|\.\d+)([eE][-+]?\d+)?$`)

// reserved are the plain scalars a YAML 1.2 core-schema reader resolves to
// something other than a string; stringify quotes them so they round-trip.
var reserved = map[string]bool{
	"true": true, "false": true, "True": true, "False": true, "TRUE": true, "FALSE": true,
	"null": true, "Null": true, "NULL": true, "~": true,
}

// yamlQuote picks a scalar style the way stringify does: plain when it reads
// back as this exact string, single quotes otherwise, double quotes when the
// value cannot be written in a single-quoted (or block) scalar at all.
func yamlQuote(s string) string {
	if s == "" {
		return `""`
	}
	if strings.ContainsAny(s, "\n\r") || hasControl(s) {
		return doubleQuoted(s)
	}
	if plainSafe(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func hasControl(s string) bool {
	for _, r := range s {
		if (r < 0x20 && r != '\t') || r == 0x7f {
			return true
		}
	}
	return false
}

func plainSafe(s string) bool {
	if strings.HasPrefix(s, " ") || strings.HasSuffix(s, " ") ||
		strings.HasPrefix(s, "\t") || strings.HasSuffix(s, "\t") {
		return false
	}
	switch s[0] {
	case '-', '?': // an indicator only when followed by a space (or alone)
		if len(s) == 1 || s[1] == ' ' {
			return false
		}
	case ':', ',', '[', ']', '{', '}', '#', '&', '*', '!', '|', '>', '\'', '"', '%', '@', '`':
		return false
	}
	if strings.Contains(s, ": ") || strings.HasSuffix(s, ":") || strings.Contains(s, " #") {
		return false
	}
	if reserved[s] || numLike.MatchString(s) {
		return false
	}
	return true
}

func doubleQuoted(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// indentFragment is the route's own transform: every non-empty line of the
// stringify([item]) output gains two spaces so the fragment pastes straight
// under a `badges:` key (the trailing newline becomes an empty final line and
// stays untouched).
func indentFragment(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = "  " + l
		}
	}
	return strings.Join(lines, "\n")
}
