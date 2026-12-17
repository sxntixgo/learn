package content

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Schema documents are parsed into an order-preserving form rather than
// map[string]any because AJV compiles keywords — and therefore reports errors
// — in the order properties appear in the schema FILE. Go maps iterate in
// random order, so validating `properties` straight from a map would shuffle
// error lists that schemas/*.json and testdata/validate.json pin exactly.

// sobj is one JSON object with its member names kept in document order.
type sobj struct {
	keys []string
	vals map[string]any
}

func (o *sobj) get(key string) (any, bool) {
	v, ok := o.vals[key]
	return v, ok
}

// sub returns a nested object member, e.g. the `properties` table.
func (o *sobj) sub(key string) (*sobj, bool) {
	v, ok := o.vals[key]
	if !ok {
		return nil, false
	}
	s, ok := v.(*sobj)
	return s, ok
}

// parseSchemaValue decodes a schema document keeping object member order and
// number literals verbatim (json.Number), mirroring how AJV sees the raw JSON.
func parseSchemaValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			o := &sobj{vals: map[string]any{}}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k, ok := keyTok.(string)
				if !ok {
					return nil, fmt.Errorf("expected object key, got %v", keyTok)
				}
				v, err := parseSchemaValue(dec)
				if err != nil {
					return nil, err
				}
				o.keys = append(o.keys, k)
				o.vals[k] = v
			}
			if _, err := dec.Token(); err != nil { // consume '}'
				return nil, err
			}
			return o, nil
		case '[':
			var a []any
			for dec.More() {
				v, err := parseSchemaValue(dec)
				if err != nil {
					return nil, err
				}
				a = append(a, v)
			}
			if _, err := dec.Token(); err != nil { // consume ']'
				return nil, err
			}
			return a, nil
		default:
			return nil, fmt.Errorf("unexpected delimiter %v", t)
		}
	case json.Number:
		return t, nil
	default:
		return t, nil
	}
}

func parseSchema(raw []byte) (*sobj, error) {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	v, err := parseSchemaValue(dec)
	if err != nil {
		return nil, err
	}
	root, ok := v.(*sobj)
	if !ok {
		return nil, fmt.Errorf("schema root is not an object")
	}
	return root, nil
}

// schemaDoc is one embedded schema document plus its $id-keyed place in the
// registry, mirroring how ajv.addSchema registers badge.schema.json before
// course.schema.json compiles (course's `badges` array $refs it by $id).
type schemaDoc struct {
	url  string
	root *sobj
}

func docID(root *sobj) string {
	if id, ok := root.vals["$id"].(string); ok {
		return id
	}
	return ""
}

// resolveRef follows a $ref (local "#/..." or cross-document URL with an
// optional pointer fragment) and returns the target node together with the
// document it now lives in, so nested local refs resolve against that file.
func (v *validator) resolveRef(ref, curURL string) (*sobj, string, error) {
	base, frag := ref, ""
	if i := strings.Index(ref, "#"); i >= 0 {
		base, frag = ref[:i], ref[i+1:]
	}
	targetURL := curURL
	if base != "" {
		targetURL = base
	}
	doc, ok := v.docs[targetURL]
	if !ok {
		return nil, "", fmt.Errorf("can't resolve reference %s", ref)
	}
	node := doc.root
	if frag == "" {
		return node, targetURL, nil
	}
	cur := any(node)
	for _, tok := range strings.Split(strings.TrimPrefix(frag, "/"), "/") {
		tok = strings.ReplaceAll(tok, "~1", "/")
		tok = strings.ReplaceAll(tok, "~0", "~")
		switch c := cur.(type) {
		case *sobj:
			next, ok := c.vals[tok]
			if !ok {
				return nil, "", fmt.Errorf("can't resolve reference %s", ref)
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(tok)
			if err != nil || i < 0 || i >= len(c) {
				return nil, "", fmt.Errorf("can't resolve reference %s", ref)
			}
			cur = c[i]
		default:
			return nil, "", fmt.Errorf("can't resolve reference %s", ref)
		}
	}
	target, ok := cur.(*sobj)
	if !ok {
		return nil, "", fmt.Errorf("reference %s does not point at a schema object", ref)
	}
	return target, targetURL, nil
}

// numberLiteral renders a schema-side json.Number exactly as written in the
// file ("must be >= 1", never "1.0" or "1e0"), matching how AJV interpolates
// the keyword value into its message.
func numberLiteral(n json.Number) string {
	return n.String()
}
