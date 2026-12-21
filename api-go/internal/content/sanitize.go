package content

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// ---------------------------------------------------------------------------
// Output sanitization (design §8.1), the Go port of the retired Node implementation
//
// The policy is DATA, not code: testdata/sanitize_schemas.json holds the two
// EFFECTIVE hast-util-sanitize schemas (the GitHub default merged with sanitize.ts's
// bigger `strip` list, and the SVG figure schema) plus, for every hast property
// name used in them, its real attribute spelling per namespace and its value kind.
// Embedding that file keeps one source of truth — the JSON is it; changing the policy means editing that file, not Go code (its Node-era regeneration script was retired with `api/`).
//
// What follows reimplements the two library halves the TS pipeline runs:
// hast-util-sanitize (allowlist walk) and hast-util-to-html (serialization).
// ---------------------------------------------------------------------------

//go:embed testdata/sanitize_schemas.json
var sanitizeSchemasJSON []byte

const (
	spaceHTML = iota
	spaceSVG
)

// hastProp is one entry of the `properties` table for one namespace: how a hast
// property name maps back to an attribute and what kind of value it holds.
type hastProp struct {
	attribute       string
	boolean         bool
	overloaded      bool
	number          bool
	commaSeparated  bool
	spaceSeparated  bool
	commaOrSpaceSep bool
}

// hastSpace is the whole `properties` table seen from one namespace, indexed by
// lowercase attribute spelling (what an HTML parser hands us) as well as by name.
type hastSpace struct {
	byAttr map[string]string // lowercase attribute -> property name
	props  map[string]hastProp
}

// attrRule is one entry of a schema's `attributes` list for a tag: the property
// name plus, when written as [name, value], the constraint on its value.
type attrRule struct {
	property string
	wantTrue bool   // [name, true]: only the boolean value true passes
	exact    string // [name, "checkbox"]: this exact string
	hasExact bool
	re       *regexp.Regexp // [name, /re/]: every item must match
}

func (r attrRule) constrained() bool { return r.wantTrue || r.hasExact || r.re != nil }

// keep is hast-util-sanitize's per-value test: an exact string must match it, a
// regular expression must match the whole value.
func (r attrRule) keep(item string) bool {
	switch {
	case r.hasExact:
		return item == r.exact
	case r.re != nil:
		return r.re.MatchString(item)
	default:
		return true
	}
}

// matches tests a whole value; list-valued properties are filtered per item by
// keep instead, so only constrained scalars fail entirely here.
func (r attrRule) matches(v attrValue) bool {
	if !r.constrained() {
		return true
	}
	if v.isBool {
		return r.wantTrue
	}
	if r.wantTrue || len(v.items) == 0 {
		return false // [name, true] accepts only the boolean form
	}
	for _, item := range v.items {
		if !r.keep(item) {
			return false
		}
	}
	return true
}

// attrValue is a kept attribute's value: either the boolean true (a present
// boolean attribute) or the list of strings hast holds for it.
type attrValue struct {
	isBool bool
	items  []string
}

type requiredProp struct {
	property string
	value    attrValue
}

// sanitizeSchema mirrors one hast-util-sanitize Schema as recorded in
// testdata/sanitize_schemas.json. Tag and property keys are lowercase where the
// comparison is, canonical where the output has to be.
type sanitizeSchema struct {
	allowComments bool
	tagNames      map[string]string   // lowercase tag -> canonical spelling from the schema
	strip         map[string]bool     // lowercase tags removed WITH their content
	ancestors     map[string][]string // lowercase tag -> lowercase allowed ancestors
	attributes    map[string][]attrRule
	protocols     map[string][]string // property -> allowed URL protocols
	required      map[string][]requiredProp
	clobber       map[string]bool // properties prefixed with clobberPrefix
	clobberPrefix string
}

// rule finds the definition of a property for a tag: the tag's own list first,
// then the `*` catch-all (hast merges them; no schema here lists one property
// twice, so precedence is only future-proofing).
func (s *sanitizeSchema) rule(tag, property string) (attrRule, bool) {
	for _, list := range [][]attrRule{s.attributes[tag], s.attributes["*"]} {
		for _, r := range list {
			if r.property == property {
				return r, true
			}
		}
	}
	return attrRule{}, false
}

type sanitizeData struct {
	spaces [2]hastSpace
	prose  *sanitizeSchema
	svg    *sanitizeSchema
}

var schemas = loadSanitizeSchemas()

func loadSanitizeSchemas() sanitizeData {
	var raw struct {
		// properties is keyed by hast property name and then by space: the same
		// attribute spelling means a different thing in HTML and in SVG.
		Properties map[string]map[string]struct {
			Attribute             string `json:"attribute"`
			Boolean               bool   `json:"boolean"`
			OverloadedBoolean     bool   `json:"overloadedBoolean"`
			Number                bool   `json:"number"`
			SpaceSeparated        bool   `json:"spaceSeparated"`
			CommaSeparated        bool   `json:"commaSeparated"`
			CommaOrSpaceSeparated bool   `json:"commaOrSpaceSeparated"`
		} `json:"properties"`
		Prose rawSchema `json:"prose"`
		SVG   rawSchema `json:"svg"`
	}
	if err := json.Unmarshal(sanitizeSchemasJSON, &raw); err != nil {
		panic(fmt.Sprintf("sanitize_schemas.json unparseable: %v", err))
	}

	var data sanitizeData
	for i, name := range []string{"html", "svg"} {
		sp := hastSpace{byAttr: map[string]string{}, props: map[string]hastProp{}}
		for property, spaces := range raw.Properties {
			info, ok := spaces[name]
			if !ok {
				continue
			}
			sp.props[property] = hastProp{
				attribute:       info.Attribute,
				boolean:         info.Boolean,
				overloaded:      info.OverloadedBoolean,
				number:          info.Number,
				commaSeparated:  info.CommaSeparated,
				spaceSeparated:  info.SpaceSeparated,
				commaOrSpaceSep: info.CommaOrSpaceSeparated,
			}
			sp.byAttr[strings.ToLower(info.Attribute)] = property
		}
		data.spaces[i] = sp
	}
	data.prose = raw.Prose.compile()
	data.svg = raw.SVG.compile()
	return data
}

// rawSchema is the JSON shape of one recorded schema, before its lists become
// lookups. `required` stays raw because encoding/json maps lose key order and
// required attributes are appended in it.
type rawSchema struct {
	AllowComments bool                         `json:"allowComments"`
	Ancestors     map[string][]string          `json:"ancestors"`
	Attributes    map[string][]json.RawMessage `json:"attributes"`
	Clobber       []string                     `json:"clobber"`
	ClobberPrefix string                       `json:"clobberPrefix"`
	Protocols     map[string][]string          `json:"protocols"`
	Required      json.RawMessage              `json:"required"`
	Strip         []string                     `json:"strip"`
	TagNames      []string                     `json:"tagNames"`
}

func (r rawSchema) compile() *sanitizeSchema {
	s := &sanitizeSchema{
		allowComments: r.AllowComments,
		tagNames:      map[string]string{},
		strip:         map[string]bool{},
		ancestors:     map[string][]string{},
		attributes:    map[string][]attrRule{},
		protocols:     r.Protocols,
		required:      map[string][]requiredProp{},
		clobber:       map[string]bool{},
		clobberPrefix: r.ClobberPrefix,
	}
	if s.protocols == nil {
		s.protocols = map[string][]string{}
	}
	for _, tag := range r.TagNames {
		s.tagNames[strings.ToLower(tag)] = tag
	}
	for _, tag := range r.Strip {
		s.strip[strings.ToLower(tag)] = true
	}
	for tag, list := range r.Ancestors {
		var wants []string
		for _, a := range list {
			wants = append(wants, strings.ToLower(a))
		}
		s.ancestors[strings.ToLower(tag)] = wants
	}
	for tag, list := range r.Attributes {
		key := strings.ToLower(tag) // "*" stays "*"
		for _, entry := range list {
			rule, err := compileAttrRule(entry)
			if err != nil {
				panic(fmt.Sprintf("sanitize_schemas.json attribute %s/%s: %v", tag, string(entry), err))
			}
			s.attributes[key] = append(s.attributes[key], rule)
		}
	}
	for _, property := range r.Clobber {
		s.clobber[property] = true
	}
	for _, entry := range orderedObject(r.Required) {
		tag := strings.ToLower(entry.key)
		var props []requiredProp
		for _, kv := range orderedObject(entry.value) {
			var value any
			if err := json.Unmarshal(kv.value, &value); err != nil {
				panic(fmt.Sprintf("sanitize_schemas.json required %s: %v", kv.value, err))
			}
			req := requiredProp{property: kv.key}
			switch v := value.(type) {
			case bool:
				req.value = attrValue{isBool: true}
			case string:
				req.value = attrValue{items: []string{v}}
			default:
				panic(fmt.Sprintf("sanitize_schemas.json required %s/%s: unsupported value", tag, req.property))
			}
			props = append(props, req)
		}
		s.required[tag] = props
	}
	return s
}

// compileAttrRule turns one `attributes` entry — "name" or ["name", constraint]
// with constraint a boolean, an exact string or {regexp, flags}.
func compileAttrRule(entry json.RawMessage) (attrRule, error) {
	var name string
	if err := json.Unmarshal(entry, &name); err == nil {
		return attrRule{property: name}, nil
	}
	var pair []json.RawMessage
	if err := json.Unmarshal(entry, &pair); err != nil || len(pair) != 2 {
		return attrRule{}, fmt.Errorf("not a string or [name, value] pair")
	}
	if err := json.Unmarshal(pair[0], &name); err != nil {
		return attrRule{}, fmt.Errorf("property name is not a string")
	}
	rule := attrRule{property: name}
	var (
		flag  bool
		exact string
		re    struct {
			Regexp string `json:"regexp"`
			Flags  string `json:"flags"`
		}
	)
	if err := json.Unmarshal(pair[1], &flag); err == nil {
		if !flag {
			return attrRule{}, fmt.Errorf("constraint must be true")
		}
		rule.wantTrue = true
		return rule, nil
	}
	if err := json.Unmarshal(pair[1], &exact); err == nil {
		rule.exact, rule.hasExact = exact, true
		return rule, nil
	}
	if err := json.Unmarshal(pair[1], &re); err == nil && re.Regexp != "" {
		pattern := re.Regexp
		if strings.Contains(re.Flags, "i") {
			pattern = "(?i)" + pattern
		}
		rule.re = regexp.MustCompile(pattern)
		return rule, nil
	}
	return attrRule{}, fmt.Errorf("unsupported constraint %s", pair[1])
}

// orderedObject decodes a JSON object into key/value pairs in the order the file
// wrote them (encoding/json's maps do not keep it).
type orderedEntry struct {
	key   string
	value json.RawMessage
}

func orderedObject(raw json.RawMessage) []orderedEntry {
	if len(raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil { // '{'
		panic(fmt.Sprintf("sanitize_schemas.json: expected an object: %v", err))
	}
	var out []orderedEntry
	for dec.More() {
		token, err := dec.Token() // the key
		if err != nil {
			panic(fmt.Sprintf("sanitize_schemas.json: bad object key: %v", err))
		}
		key, ok := token.(string)
		if !ok {
			panic(fmt.Sprintf("sanitize_schemas.json: object key is not a string: %v", token))
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			panic(fmt.Sprintf("sanitize_schemas.json: bad object value: %v", err))
		}
		out = append(out, orderedEntry{key: key, value: value})
	}
	return out
}

// SanitizeProseHTML sanitizes a fragment of prose HTML against the GitHub
// schema plus sanitize.ts's wider `strip` list (proseSanitizeSchema).
func SanitizeProseHTML(input string) string {
	return sanitizeFragment(schemas.prose, input)
}

// SanitizeSVG sanitizes an SVG document against the figure schema
// (svgSanitizeSchema): drawing primitives and presentation attributes only.
func SanitizeSVG(input string) string {
	return sanitizeFragment(schemas.svg, input)
}

func sanitizeFragment(schema *sanitizeSchema, input string) string {
	// The HTML parser in body context — for SVG that means foreign-content mode,
	// the same code path a browser takes, and no DTD processing at all.
	body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(input), body)
	if err != nil {
		return ""
	}
	s := sanitizer{schema: schema}
	s.children(nodes, spaceHTML, nil)
	return s.out.String()
}

type sanitizer struct {
	schema *sanitizeSchema
	out    strings.Builder
}

func (s *sanitizer) children(nodes []*html.Node, space int, ancestors []string) {
	for _, n := range nodes {
		switch n.Type {
		case html.TextNode:
			s.out.WriteString(escapeText(n.Data))
		case html.CommentNode:
			if s.schema.allowComments {
				fmt.Fprintf(&s.out, "<!--%s-->", n.Data)
			}
		case html.DoctypeNode: // allowDoctypes is false in both schemas
		case html.ElementNode:
			s.element(n, space, ancestors)
		}
	}
}

var voidElements = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true,
	"img": true, "input": true, "link": true, "meta": true, "param": true,
	"source": true, "track": true, "wbr": true,
}

var (
	// hast-util-to-html escapes text with the subset "< &", numeric references;
	// attributes quoted with " escape & " ' ` — nothing else, so < > tabs stay raw.
	textEscaper = strings.NewReplacer("&", "&#x26;", "<", "&#x3C;")
	attrEscaper = strings.NewReplacer("&", "&#x26;", `"`, "&#x22;", "'", "&#x27;", "`", "&#x60;")
)

func escapeText(s string) string { return textEscaper.Replace(s) }

func (s *sanitizer) element(n *html.Node, space int, ancestors []string) {
	lower := strings.ToLower(n.Data)
	canonical, allowed := s.schema.tagNames[lower]
	if !allowed {
		// "strip" deletes the subtree; anything else unknown is unwrapped so its
		// children (and their text) stay in place.
		if s.schema.strip[lower] {
			return
		}
		s.childNodes(n, space, ancestors)
		return
	}
	if wants, ok := s.schema.ancestors[lower]; ok && !hasAncestor(ancestors, wants) {
		return // e.g. a <td> that never reached a <table>: content and all, gone
	}

	// Entering <svg> switches to the SVG namespace, which changes both the
	// attribute spellings looked up here and the serialization below (SVG
	// elements are always paired; nothing in this schema is void).
	if lower == "svg" {
		space = spaceSVG
	}

	s.out.WriteString("<" + canonical)
	kept := map[string]bool{}
	for _, a := range n.Attr {
		name := a.Key
		if a.Namespace != "" {
			name = a.Namespace + ":" + a.Key // xlink:href and friends
		}
		property, known := schemas.spaces[space].byAttr[strings.ToLower(name)]
		if !known {
			continue // an attribute no schema names (onerror, onload, style…) never reaches the allowlist
		}
		rule, defined := s.schema.rule(lower, property)
		if !defined {
			continue
		}
		value, ok := s.value(space, property, a.Val, rule)
		if !ok {
			continue
		}
		writeAttr(&s.out, schemas.spaces[space].props[property], value)
		kept[property] = true
	}
	for _, req := range s.schema.required[lower] {
		if kept[req.property] {
			continue
		}
		writeAttr(&s.out, schemas.spaces[space].props[req.property], req.value)
	}
	s.out.WriteString(">")

	if space == spaceHTML && voidElements[canonical] {
		return
	}
	s.childNodes(n, space, append(ancestors, lower))
	fmt.Fprintf(&s.out, "</%s>", canonical)
}

func (s *sanitizer) childNodes(n *html.Node, space int, ancestors []string) {
	// parse5 keeps <template> content in a separate document fragment that
	// hast never sees: a template contributes nothing at all.
	if n.DataAtom == atom.Template {
		return
	}
	var kids []*html.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		// x/net/html parses <noscript> content as raw text (it assumes scripting);
		// parse5 runs with scripting off, so re-parse the text into the nodes
		// hast-util-from-html would have produced.
		if c.Type == html.TextNode && n.DataAtom == atom.Noscript {
			body := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
			if parsed, err := html.ParseFragment(strings.NewReader(c.Data), body); err == nil {
				kids = append(kids, parsed...)
				continue
			}
		}
		kids = append(kids, c)
	}
	s.children(kids, space, ancestors)
}

// numberToString renders a float the way String(n) does in JavaScript: hastscript
// decoded e.g. stroke-miterlimit="4" into a number and hast-util-to-html prints
// it back with ToString, which is not Go's formatting (1e-7 not 1e-07, no
// exponent below 1e21), so the ECMA rule is spelled out here.
func numberToString(n float64) string {
	switch {
	case math.IsNaN(n):
		return "NaN"
	case math.IsInf(n, 1):
		return "Infinity"
	case math.IsInf(n, -1):
		return "-Infinity"
	}
	if n == math.Trunc(n) && math.Abs(n) < 1e21 {
		return strconv.FormatInt(int64(n), 10) // integers: plain digits
	}
	mant, expText, _ := strings.Cut(strconv.FormatFloat(n, 'e', -1, 64), "e")
	exp, err := strconv.Atoi(expText)
	if err != nil {
		return mant // unreachable for finite n
	}
	sign := ""
	if strings.HasPrefix(mant, "-") {
		sign, mant = "-", mant[1:]
	}
	digits := strings.ReplaceAll(mant, ".", "")
	k := exp + 1 // how many digits sit before the decimal point
	switch {
	case k > 21 || k <= -6: // exponential form
		frac := ""
		if len(digits) > 1 {
			frac = "." + digits[1:]
		}
		expSign := "+"
		if exp < 0 {
			expSign, exp = "-", -exp
		}
		return sign + digits[:1] + frac + "e" + expSign + strconv.Itoa(exp)
	case k > 0:
		if len(digits) <= k { // integers never reach here; pad defensively
			return sign + digits + strings.Repeat("0", k-len(digits))
		}
		return sign + digits[:k] + "." + digits[k:]
	default: // -6 < k <= 0: leading zeros after "0."
		return sign + "0." + strings.Repeat("0", -k) + digits
	}
}

// value validates one attribute value against the schema's protocol list, its
// rule and the clobber prefix, in that order — hast-util-sanitize checks the URL
// before any allow-list. Space- and comma-separated properties arrive from the
// parser as token lists (hastscript splits them), so a constraint filters their
// items instead of rejecting the whole attribute: class="nope x language-rs"
// keeps "language-rs", and keeping nothing still writes an empty class="".
func (s *sanitizer) value(space int, property, raw string, rule attrRule) (attrValue, bool) {
	info := schemas.spaces[space].props[property]
	value := attrValue{}
	list := false
	switch {
	case (info.boolean || info.overloaded) && (raw == "" || strings.EqualFold(raw, info.attribute)):
		// hastscript's parsePrimitive: a boolean attribute reads as the boolean
		// true when it has no value or its own name as one ("checked=checked");
		// any other text ("open=false") stays a string.
		value.isBool = true
	case info.number && raw != "":
		if n, ok := jsNumber(strings.TrimSpace(raw)); ok {
			value.items = []string{numberToString(n)} // hastscript decodes numbers; to-html prints them back
		} else {
			value.items = []string{raw} // Number("nope") is NaN, which parsePrimitive leaves a string
		}
	case info.spaceSeparated:
		value.items, list = parseSpaces(raw), true
	case info.commaOrSpaceSep:
		value.items, list = parseSpaces(strings.Join(parseCommas(raw), " ")), true
	case info.commaSeparated:
		value.items, list = parseCommas(raw), true
	default:
		value.items = []string{raw}
	}
	if protocols := s.schema.protocols[property]; len(protocols) > 0 && !allowedProtocol(value.items, protocols) {
		return value, false
	}
	if constrained := rule.constrained(); list && constrained {
		var kept []string
		for _, item := range value.items {
			if rule.keep(item) {
				kept = append(kept, item)
			}
		}
		value.items = kept
	} else if !rule.matches(value) {
		return value, false
	}
	if s.schema.clobber[property] && s.schema.clobberPrefix != "" {
		for i, item := range value.items {
			value.items[i] = s.schema.clobberPrefix + item
		}
	}
	return value, true
}

// parseSpaces and parseCommas are space-separated-tokens and
// comma-separated-tokens: runs of whitespace split (and trim away), commas split
// with each token trimmed — an empty token survives unless it trails the value.
var whitespaceRun = regexp.MustCompile(`[\t\n\f\r ]+`)

func parseSpaces(raw string) []string {
	trimmed := strings.Trim(raw, " \t\n\v\f\r")
	if trimmed == "" {
		return nil
	}
	return whitespaceRun.Split(trimmed, -1)
}

func parseCommas(raw string) []string {
	var tokens []string
	for start := 0; ; {
		end, last := len(raw), false
		if comma := strings.IndexByte(raw[start:], ','); comma >= 0 {
			end = start + comma
		} else {
			last = true
		}
		token := strings.Trim(raw[start:end], " \t\n\v\f\r")
		if token != "" || !last {
			tokens = append(tokens, token)
		}
		start = end + 1
		if last {
			return tokens
		}
	}
}

// allowedProtocol refuses a URL whose scheme is not listed — hast-util-sanitize's
// safeProtocol. A ':' after the first '?', '#' or '/' is part of a query,
// fragment or path, not a scheme; everything else must match an allowlisted
// protocol exactly, byte for byte, which is what rejects "HTTPS:" and
// "JaVaScRiPt:" alike (" javascript:", "java\tscript:" never reach here because
// the parser already turned those characters into something else).
func allowedProtocol(items, protocols []string) bool {
	for _, url := range items {
		colon := strings.IndexByte(url, ':')
		if colon < 0 {
			continue
		}
		slash := strings.IndexByte(url, '/')
		query := strings.IndexByte(url, '?')
		hash := strings.IndexByte(url, '#')
		if (slash > -1 && slash < colon) || (query > -1 && query < colon) || (hash > -1 && hash < colon) {
			continue // the colon cannot introduce a scheme from here on
		}
		found := false
		for _, allowed := range protocols {
			if colon == len(allowed) && url[:colon] == allowed {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func hasAncestor(chain, wants []string) bool {
	for _, have := range chain {
		for _, want := range wants {
			if have == want {
				return true
			}
		}
	}
	return false
}

// writeAttr serializes one kept attribute the way hast-util-to-html does: name
// alone for a boolean, otherwise quoted with &, < and " escaped; list values are
// joined back with " " or ", ".
func writeAttr(out *strings.Builder, info hastProp, value attrValue) {
	out.WriteString(" ")
	out.WriteString(info.attribute)
	if value.isBool {
		return
	}
	separator := " "
	if info.commaSeparated {
		separator = ", " // comma-separated-tokens stringify pads by default
	}
	quoted := ""
	for i, item := range value.items {
		if i > 0 {
			quoted += separator
		}
		quoted += item
	}
	out.WriteString(`="`)
	out.WriteString(attrEscaper.Replace(quoted))
	out.WriteString(`"`)
}
