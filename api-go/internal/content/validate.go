package content

import (
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Go port of the retired Node implementation The TS side runs AJV 2020 with
// {allErrors: true, strict: true, discriminator: true}; this package must
// reproduce its OBSERVABLE output — validity verdicts and the flat error list
// (instancePath + message) in AJV's exact order and wording — because those
// messages are what import failures surface to content authors (design §8),
// and testdata/validate.json pins them vector by vector.
//
// Why not github.com/santhosh-tekuri/jsonschema/v6: it has no discriminator
// support at all, its error tree carries no schemaPath equivalent for the
// per-branch filtering AJV's output implies here, and its kinds do not
// distinguish const from enum ("must be equal to constant" vs "must be equal
// to one of the allowed values"). Reproducing AJV 8 semantics on top of it
// would need a custom vocabulary plus a translation layer with more special
// cases than this ~400-line direct walk, which follows only the keywords the
// three embedded schemas actually use.

//go:embed schemas/course.schema.json schemas/badge.schema.json schemas/blocks.schema.json
var schemaFS embed.FS

// schemaFiles names the embedded copies; TestEmbeddedSchemasMatchRepoRoot
// fails if one drifts from ../../../schemas/.
var schemaFiles = map[string]string{
	"course.schema.json": "schemas/course.schema.json",
	"badge.schema.json":  "schemas/badge.schema.json",
	"blocks.schema.json": "schemas/blocks.schema.json",
}

type ValidationError struct {
	// Path is a JSON Pointer (RFC 6901) to the offending location, "/" for
	// the root — AJV's instancePath with validate.ts's empty-string mapping.
	Path    string `json:"path"`
	Message string `json:"message"`
}

type ValidationResult struct {
	Valid  bool              `json:"valid"`
	Errors []ValidationError `json:"errors"`
}

type validator struct {
	docs map[string]*schemaDoc
}

var sharedValidator = newRegistry()

func newRegistry() *validator {
	v := &validator{docs: map[string]*schemaDoc{}}
	for _, name := range []string{"badge.schema.json", "course.schema.json", "blocks.schema.json"} {
		raw, err := schemaFS.ReadFile(schemaFiles[name])
		if err != nil {
			panic(fmt.Sprintf("embedded %s missing: %v", name, err))
		}
		root, err := parseSchema(raw)
		if err != nil {
			panic(fmt.Sprintf("embedded %s unparseable: %v", name, err))
		}
		id := docID(root)
		if id == "" {
			panic(name + " has no $id")
		}
		v.docs[id] = &schemaDoc{url: id, root: root}
	}
	return v
}

const badgeSchemaURL = "https://learn-app.example/schemas/badge.schema.json"
const courseSchemaURL = "https://learn-app.example/schemas/course.schema.json"
const blocksSchemaURL = "https://learn-app.example/schemas/blocks.schema.json"

// criteriaBranches mirrors validate.ts's CRITERIA_BRANCHES: the badge schema
// file itself is the only list of criteria types — each oneOf branch's
// properties.type.const is read off the schema, never re-declared here.
func (v *validator) criteriaBranches() []struct {
	Type  string
	Index int
} {
	criteria, _ := v.docs[badgeSchemaURL].root.sub("$defs")
	crit, ok := criteria.sub("criteria")
	if !ok {
		panic("badge schema has no $defs/criteria")
	}
	branches, _ := crit.vals["oneOf"].([]any)
	out := make([]struct {
		Type  string
		Index int
	}, 0, len(branches))
	for i, b := range branches {
		branch, ok := b.(*sobj)
		if !ok {
			continue
		}
		name := "?"
		if props, ok := branch.sub("properties"); ok {
			if t, ok := props.sub("type"); ok {
				if c, ok := t.vals["const"].(string); ok {
					name = c
				}
			}
		}
		out = append(out, struct {
			Type  string
			Index int
		}{name, i})
	}
	return out
}

// BadgeCriterionTypes is BADGE_CRITERION_TYPES: the eight type names, read
// off schemas/badge.schema.json — never a second hand-kept list.
func BadgeCriterionTypes() []string {
	branches := sharedValidator.criteriaBranches()
	out := make([]string, len(branches))
	for i, b := range branches {
		out[i] = b.Type
	}
	return out
}

// ---------------------------------------------------------------------------
// Public entry points — the four functions of validate.ts.
// ---------------------------------------------------------------------------

// ValidateCourseManifest validates a parsed course.yaml against
// schemas/course.schema.json.
func ValidateCourseManifest(obj any) ValidationResult {
	return sharedValidator.validateRoot(courseSchemaURL, obj)
}

// ValidateBlocks validates a lesson's block array against blocks.schema.json.
func ValidateBlocks(arr any) ValidationResult {
	return sharedValidator.validateRoot(blocksSchemaURL, arr)
}

// ValidateBadge validates one badge definition against badge.schema.json —
// validate.ts compiles a bare {$ref: <badge id>} document, which is exactly
// "validate against the badge schema root".
func ValidateBadge(obj any) ValidationResult {
	return sharedValidator.validateRoot(badgeSchemaURL, obj)
}

// ValidateBadgeCriteria validates a bare criteria object — THE CLOSED
// VOCABULARY of design §9.3 — by dispatching on `type` and compiling ONLY
// the matching branch, so `{type: "streak_days", dayz: 7}` reports about
// `dayz`, not 23 errors from all eight branches (validate.ts's rationale).
func ValidateBadgeCriteria(obj any) ValidationResult {
	m, ok := obj.(map[string]any)
	if !ok {
		return invalid(ValidationError{Path: "/", Message: "must be a criteria object"})
	}
	typeName, ok := m["type"].(string)
	if !ok {
		return invalid(ValidationError{Path: "/type", Message: "is required and must be a string"})
	}
	for _, b := range sharedValidator.criteriaBranches() {
		if b.Type != typeName {
			continue
		}
		node, url, err := sharedValidator.resolveRef(
			fmt.Sprintf("%s#/$defs/criteria/oneOf/%d", badgeSchemaURL, b.Index), "")
		if err != nil {
			panic(err)
		}
		var errs []ValidationError
		sharedValidator.validate(node, url, obj, "/", &errs)
		return toResult(errs)
	}
	names := BadgeCriterionTypes()
	return invalid(ValidationError{
		Path:    "/type",
		Message: fmt.Sprintf("%q is not one of the eight badge criteria types: %s", typeName, strings.Join(names, ", ")),
	})
}

func (v *validator) validateRoot(docURL string, inst any) ValidationResult {
	var errs []ValidationError
	v.validate(v.docs[docURL].root, docURL, inst, "/", &errs)
	return toResult(errs)
}

func toResult(errs []ValidationError) ValidationResult {
	if errs == nil {
		errs = []ValidationError{}
	}
	return ValidationResult{Valid: len(errs) == 0, Errors: errs}
}

func invalid(e ValidationError) ValidationResult {
	return ValidationResult{Valid: false, Errors: []ValidationError{e}}
}

// ---------------------------------------------------------------------------
// The walk. AJV v8 does not run a node's keywords in file order: it compiles
// them into fixed rule groups and runs [any-typed rules — const, enum, oneOf —
// then the type-guarded groups number, string, array, object] (compile/rules.js
// + vocabularies registration). Two consequences shape this function:
//
//   - A wrong-typed instance still runs the any-group. Where the "must be X"
//     error lands depends on the node: if its single declared type has a rule
//     in that type's guarded group (required, minLength, items, discriminator…)
//     AJV reports it at the end of that group — after the any-group errors;
//     otherwise (multi-type nodes, integer/boolean/null, or a lone {type,const})
//     it is reported up front, before them. See leadingTypeError.
//   - Each guarded group runs whenever the INSTANCE has that kind, regardless
//     of what the schema declared — so `integer` data failing 2.5 reports both
//     "must be integer" and its minimum violation. The switch below on the
//     instance's Go kind reproduces exactly those guards.
// ---------------------------------------------------------------------------

func (v *validator) validate(sch *sobj, docURL string, inst any, path string, errs *[]ValidationError) {
	if ref, ok := sch.vals["$ref"].(string); ok {
		target, url, err := v.resolveRef(ref, docURL)
		if err != nil {
			report(errs, path, err.Error())
			return
		}
		v.validate(target, url, inst, path, errs)
		return // our schemas use bare {$ref} documents; no sibling keywords to apply
	}

	want, typed := sch.vals["type"]
	typeBad := typed && !matchesType(want, inst)
	leading := leadingTypeError(sch)
	if typeBad && leading {
		report(errs, path, "must be "+typeNames(want))
	}
	v.validateAnyKind(sch, docURL, inst, path, errs)
	if typeBad {
		if !leading {
			// AJV reports it at the failing guarded group's `else` — after the any-group.
			report(errs, path, "must be "+typeNames(want))
		}
		// Nothing else on this node can fire unless the instance's own kind is a
		// guarded group this schema actually populates (e.g. 2.5 vs integer+minimum).
		if !unguardedKindPossible(sch, inst) {
			return
		}
	}

	// The type-guarded groups, entered by the instance's kind (AJV guards on the
	// data, not on the schema's declaration), each in AJV's rule registration order.
	switch inst := inst.(type) {
	case float64:
		validateNumber(sch, inst, path, errs)
	case string:
		validateString(sch, inst, path, errs)
	case []any:
		v.validateArray(sch, docURL, inst, path, errs)
	case map[string]any:
		v.validateObject(sch, docURL, inst, path, errs)
	}
}

func report(errs *[]ValidationError, path, message string) {
	*errs = append(*errs, ValidationError{Path: path, Message: message})
}

// validateAnyKind runs the any-typed group in AJV's registration order: const, enum, oneOf.
func (v *validator) validateAnyKind(sch *sobj, docURL string, inst any, path string, errs *[]ValidationError) {
	if c, ok := sch.get("const"); ok && !eqSchemaValue(c, inst) {
		report(errs, path, "must be equal to constant")
	}
	if enum, ok := sch.vals["enum"].([]any); ok &&
		!slices.ContainsFunc(enum, func(alt any) bool { return eqSchemaValue(alt, inst) }) {
		report(errs, path, "must be equal to one of the allowed values")
	}
	branches, ok := sch.vals["oneOf"].([]any)
	if !ok {
		return
	}
	// discriminator sits in AJV's object group even though its sibling oneOf
	// is any-typed; a discriminated union only runs on plain objects.
	d, discriminated := sch.sub("discriminator")
	if !discriminated {
		v.validateOneOf(branches, docURL, inst, path, errs)
	} else if obj, isObj := inst.(map[string]any); isObj {
		v.validateDiscriminated(branches, d, docURL, obj, path, errs)
	}
}

// validateOneOf wants exactly one matching branch. Otherwise it reports, as AJV
// with allErrors does, the failing branches' own errors and then the verdict.
// (With one match every nested error is discarded — annotation's line/lines
// oneOf relies on it.)
func (v *validator) validateOneOf(branches []any, docURL string, inst any, path string, errs *[]ValidationError) {
	var failed []ValidationError
	matched := 0
	for _, b := range branches {
		branch, ok := b.(*sobj)
		if !ok {
			continue
		}
		var buf []ValidationError
		v.validate(branch, docURL, inst, path, &buf)
		if len(buf) == 0 {
			matched++
		}
		failed = append(failed, buf...)
	}
	if matched != 1 {
		*errs = append(*errs, failed...)
		report(errs, path, "must match exactly one schema in oneOf")
	}
}

func validateNumber(sch *sobj, inst float64, path string, errs *[]ValidationError) {
	for _, kw := range []struct {
		name, op string
		ok       func(limit float64) bool
	}{
		{"minimum", ">=", func(n float64) bool { return inst >= n }},
		{"maximum", "<=", func(n float64) bool { return inst <= n }},
		{"exclusiveMinimum", ">", func(n float64) bool { return inst > n }},
		{"exclusiveMaximum", "<", func(n float64) bool { return inst < n }},
	} {
		if n, set := numLit(sch, kw.name); set && !kw.ok(n) {
			report(errs, path, fmt.Sprintf("must be %s %s", kw.op, litOf(sch, kw.name)))
		}
	}
}

// validateSize checks a minimum and a maximum count of characters or items.
func validateSize(sch *sobj, minKey, maxKey string, size int, unit, path string, errs *[]ValidationError) {
	if n, ok := numLit(sch, minKey); ok && size < int(n) {
		report(errs, path, notFewer(int(n), unit))
	}
	if n, ok := numLit(sch, maxKey); ok && size > int(n) {
		report(errs, path, notMore(int(n), unit))
	}
}

func validateString(sch *sobj, inst, path string, errs *[]ValidationError) {
	validateSize(sch, "minLength", "maxLength", utf16Len(inst), "characters", path, errs)
	if pat, ok := sch.vals["pattern"].(string); ok && !stringsMatches(pat, inst) {
		report(errs, path, fmt.Sprintf("must match pattern %q", pat))
	}
}

func (v *validator) validateArray(sch *sobj, docURL string, inst []any, path string, errs *[]ValidationError) {
	validateSize(sch, "minItems", "maxItems", len(inst), "items", path, errs)
	if items, ok := sch.vals["items"].(*sobj); ok {
		for i, el := range inst {
			v.validate(items, docURL, el, indexPath(path, i), errs)
		}
	}
	if contains, ok := sch.vals["contains"].(*sobj); ok {
		v.validateContains(sch, contains, docURL, inst, path, errs)
	}
}

func (v *validator) validateObject(sch *sobj, docURL string, inst map[string]any, path string, errs *[]ValidationError) {
	required, _ := sch.vals["required"].([]any)
	for _, r := range required {
		key, _ := r.(string)
		if _, present := inst[key]; !present {
			report(errs, path, fmt.Sprintf("must have required property '%s'", key))
		}
	}
	props, ok := sch.sub("properties")
	if !ok {
		return
	}
	if sch.vals["additionalProperties"] == false {
		for key := range inst {
			// One error PER additional property (ajv 8 allErrors behavior),
			// each at the parent path with the same message.
			if _, declared := props.vals[key]; !declared {
				report(errs, path, "must NOT have additional properties")
			}
		}
	}
	for _, key := range props.keys { // children follow the schema file's property order
		child, isSchema := props.vals[key].(*sobj)
		if val, present := inst[key]; isSchema && present {
			v.validate(child, docURL, val, childPath(path, key), errs)
		}
	}
}

// leadingTypeError reports whether AJV would emit this node's type error up
// front (coerceAndCheckDataType) instead of at the failing guarded group: that
// happens unless the schema declares exactly one of number/string/array/object
// AND uses a keyword belonging to that type's rule group. integer, boolean and
// null have no rule group; multi-type nodes check their type before anything.
func leadingTypeError(sch *sobj) bool {
	single, isStr := sch.vals["type"].(string)
	return !isStr || !usesGroup(sch, single)
}

// kindKeywords are the keywords of AJV's type-guarded rule groups. integer,
// boolean and null have no group of their own.
var kindKeywords = map[string][]string{
	"number": {"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum"},
	"string": {"minLength", "maxLength", "pattern"},
	"array":  {"minItems", "maxItems", "items", "contains"},
	"object": {"required", "additionalProperties", "properties", "discriminator"},
}

func usesGroup(sch *sobj, kind string) bool {
	return slices.ContainsFunc(kindKeywords[kind], func(kw string) bool {
		_, ok := sch.vals[kw]
		return ok
	})
}

// unguardedKindPossible reports whether the instance's kind opens one of AJV's
// guarded groups that this schema actually populates — i.e. whether keywords
// can still fire on a node whose declared type check failed (e.g. 2.5 against
// {type:"integer",minimum:1} failing integer but running minimum).
func unguardedKindPossible(sch *sobj, inst any) bool {
	switch inst.(type) {
	case float64:
		return usesGroup(sch, "number")
	case string:
		return usesGroup(sch, "string")
	case []any:
		return usesGroup(sch, "array")
	case map[string]any:
		return usesGroup(sch, "object")
	}
	return false
}

// validateContains reproduces AJV's contains/minContains failure shape as the
// blocks schema exercises it (quizQuestion.choices): when too few items match,
// each non-matching item's own errors are reported at its index path first,
// then "must contain at least N valid item(s)" on the array itself.
func (v *validator) validateContains(sch, contains *sobj, docURL string, arr []any, path string, errs *[]ValidationError) {
	min := 1
	if n, ok := numLit(sch, "minContains"); ok {
		min = int(n)
	}
	matched := 0
	var failures [][]ValidationError
	for i, el := range arr {
		var buf []ValidationError
		v.validate(contains, docURL, el, indexPath(path, i), &buf)
		if len(buf) == 0 {
			matched++
		} else {
			failures = append(failures, buf)
		}
	}
	if matched < min {
		for _, buf := range failures {
			*errs = append(*errs, buf...)
		}
		n := "1"
		if lit, ok := litOfOK(sch, "minContains"); ok {
			n = lit
		}
		*errs = append(*errs, ValidationError{Path: path,
			Message: fmt.Sprintf("must contain at least %s valid item(s)", n)})
	}
}

// validateDiscriminated is AJV's discriminator:true on a oneOf: the tag value
// (propertyName) selects ONE branch — mapping inferred from each branch's
// const/enum for that property, through its $ref — so a malformed quiz reports
// only the quiz branch instead of every branch's failures (blocks.schema.json
// $defs/block says why). An unusable or unmapped tag is one error on the node.
func (v *validator) validateDiscriminated(branches []any, d *sobj, docURL string, inst any, path string, errs *[]ValidationError) {
	propName, _ := d.vals["propertyName"].(string)
	obj, ok := inst.(map[string]any)
	tag, present := "", false
	if ok {
		tag, present = obj[propName].(string)
	}
	if !present {
		*errs = append(*errs, ValidationError{Path: path, Message: fmt.Sprintf("tag %q must be string", propName)})
		return
	}
	for _, b := range branches {
		branch, ok := b.(*sobj)
		if !ok {
			continue
		}
		target := branch
		url := docURL
		if ref, isRef := branch.vals["$ref"].(string); isRef {
			resolved, resolvedURL, err := v.resolveRef(ref, docURL)
			if err != nil {
				*errs = append(*errs, ValidationError{Path: path, Message: err.Error()})
				return
			}
			target, url = resolved, resolvedURL
		}
		props, ok := target.sub("properties")
		if !ok {
			continue
		}
		tagSchema, ok := props.sub(propName)
		if !ok {
			continue
		}
		if c, isConst := tagSchema.vals["const"]; isConst {
			if eqSchemaValue(c, tag) {
				v.validate(target, url, inst, path, errs)
				return
			}
			continue
		}
		if enum, isEnum := tagSchema.vals["enum"].([]any); isEnum {
			for _, alt := range enum {
				if eqSchemaValue(alt, tag) {
					v.validate(target, url, inst, path, errs)
					return
				}
			}
		}
	}
	*errs = append(*errs, ValidationError{Path: path,
		Message: fmt.Sprintf("value of tag %q must be in oneOf", propName)})
}

// ---------------------------------------------------------------------------
// Value helpers. Schema-side values are json.Number (verbatim literals);
// instance-side values come from encoding/json (float64), like api/'s parsed
// YAML/JSON reaching AJV.
// ---------------------------------------------------------------------------

func typeName(inst any) string {
	switch t := inst.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case float64:
		if t == math.Trunc(t) && !math.IsInf(t, 0) {
			return "integer" // JSON numbers without a fraction are AJV integers too
		}
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return "?"
}

func matchesType(want any, inst any) bool {
	names, ok := want.([]any)
	if !ok {
		names = []any{want}
	}
	got := typeName(inst)
	for _, n := range names {
		w, _ := n.(string)
		switch w {
		case got:
			return true
		case "number": // an integer instance satisfies "number" as well
			if got == "integer" {
				return true
			}
		}
	}
	return false
}

func typeNames(want any) string {
	names, ok := want.([]any)
	if !ok {
		w, _ := want.(string)
		return w
	}
	parts := make([]string, len(names))
	for i, n := range names {
		parts[i], _ = n.(string)
	}
	return strings.Join(parts, ",") // AJV's multi-type wording: "must be string,null"
}

func eqSchemaValue(schemaVal, inst any) bool {
	switch sv := schemaVal.(type) {
	case json.Number:
		f, ok := inst.(float64)
		if !ok {
			return false
		}
		n, err := sv.Float64()
		return err == nil && n == f
	default:
		return schemaVal == inst
	}
}

func numLit(s *sobj, key string) (float64, bool) {
	raw, ok := s.vals[key].(json.Number)
	if !ok {
		return 0, false
	}
	f, err := raw.Float64()
	return f, err == nil
}

func litOf(s *sobj, key string) string {
	lit, _ := litOfOK(s, key)
	return lit
}

func litOfOK(s *sobj, key string) (string, bool) {
	raw, ok := s.vals[key].(json.Number)
	if !ok {
		return "", false
	}
	return numberLiteral(raw), true
}

func notFewer(n int, unit string) string {
	return fmt.Sprintf("must NOT have fewer than %d %s", n, unit)
}

func notMore(n int, unit string) string {
	return fmt.Sprintf("must NOT have more than %d %s", n, unit)
}

// utf16Len counts JS's string length (UTF-16 code units), which is what AJV's
// minLength/maxLength measure — Go's len() would count bytes.
func utf16Len(s string) int {
	return len(utf16.Encode([]rune(s)))
}

func escapePointerToken(k string) string {
	k = strings.ReplaceAll(k, "~", "~0")
	return strings.ReplaceAll(k, "/", "~1")
}

// childPath appends one pointer token without ever producing "//" at the root
// (AJV's instancePath: "/slug", not "//slug").
func childPath(path, key string) string {
	if path == "/" {
		return "/" + escapePointerToken(key)
	}
	return path + "/" + escapePointerToken(key)
}

// indexPath renders an array index below a path, same root rule.
func indexPath(path string, i int) string {
	if path == "/" {
		return "/" + strconv.Itoa(i)
	}
	return path + "/" + strconv.Itoa(i)
}
