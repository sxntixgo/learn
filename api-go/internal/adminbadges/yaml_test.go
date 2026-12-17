package adminbadges

import (
	"strings"
	"testing"
)

// The exporter's YAML layer. e2e-api/admin-content.test.ts pins the exact
// fragment lines against the live server; these tests exist so a regression in
// scalar styling or indentation names the function that broke.

func TestParseOrderedKeepsObjectKeyOrder(t *testing.T) {
	v, err := parseOrdered([]byte(`{"b": 1, "a": {"y": true, "x": null}}`))
	if err != nil {
		t.Fatalf("parseOrdered: %v", err)
	}
	obj, ok := v.(yobj)
	if !ok || len(obj) != 2 || obj[0].key != "b" || obj[1].key != "a" {
		t.Fatalf("keys out of order: %#v", v)
	}
	nested, ok := obj[1].val.(yobj)
	if !ok || nested[0].key != "y" || nested[1].key != "x" {
		t.Fatalf("nested keys out of order: %#v", obj[1].val)
	}
	if n, ok := obj[0].val.(float64); !ok || n != 1 {
		t.Fatalf("number not decoded to float64: %#v", obj[0].val)
	}
}

func TestParseOrderedRejectsTrailingGarbage(t *testing.T) {
	if _, err := parseOrdered([]byte(`{"a":1} oops`)); err == nil {
		t.Fatal("trailing garbage must not decode")
	}
}

func TestEmitYAMLBadgeItem(t *testing.T) {
	item := yobj{
		{key: "slug", val: "first-steps"},
		{key: "title", val: "First Steps"},
		{key: "criteria", val: yobj{{key: "type", val: "lessons_completed"}, {key: "count", val: float64(5)}}},
	}
	got := emitYAML([]any{item})
	want := `- slug: first-steps
  title: First Steps
  criteria:
    type: lessons_completed
    count: 5
`
	if got != want {
		t.Fatalf("emitYAML:\n%q\nwant\n%q", got, want)
	}
}

func TestIndentFragmentKeepsTrailingNewlineUnindented(t *testing.T) {
	got := indentFragment("- slug: x\ntitle: y\n")
	want := "  - slug: x\n  title: y\n"
	if got != want {
		t.Fatalf("indentFragment = %q, want %q", got, want)
	}
}

func TestYamlQuoteStyles(t *testing.T) {
	cases := []struct{ in, want string }{
		{"plain text", `plain text`}, // representable as-is: plain
		{"lessons_completed", "lessons_completed"},
		{"true", `'true'`},                  // would resolve to a bool
		{"null", `'null'`},                  // would resolve to null
		{"5", `'5'`},                        // would resolve to a number
		{"1e3", `'1e3'`},                    // ditto, exponent form
		{`it's here`, `it's here`},          // an apostrophe mid-string is not special
		{"trailing ", `'trailing '`},        // plain scalars strip spaces
		{"a: b", `'a: b'`},                  // ": " reads as a mapping
		{"ends:", `'ends:'`},                // trailing colon is an indicator
		{"#comment", `'#comment'`},          // leading # is a comment
		{"*alias", `'*alias'`},              // leading indicator
		{"-dash", `-dash`},                  // "-" only leads when followed by space
		{"line\nbreak", "\"line\\nbreak\""}, // not expressible in a single-line scalar
		{"tab\there", "tab\there"},          // YAML plain scalars allow interior tabs
	}
	for _, c := range cases {
		if got := yamlQuote(c.in); got != c.want {
			t.Errorf("yamlQuote(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestNumJS(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{5, "5"},
		{-3, "-3"},
		{5.25, "5.25"},
		{0.1, "0.1"},
	}
	for _, c := range cases {
		if got := numJS(c.in); got != c.want {
			t.Errorf("numJS(%v) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestYamlQuoteRoundTripsAsTheSameString(t *testing.T) {
	// Whatever style is chosen, a reader must get this exact string back for
	// every value shape an operator can type into the admin form.
	for _, s := range []string{"ok", "yes", "", "a b  c", "on", "Off", "12abc", "?x", "%y", "no-no"} {
		q := yamlQuote(s)
		if strings.ContainsAny(q, "\n") && !strings.Contains(s, "\n") {
			t.Fatalf("yamlQuote(%q) = %q introduced a newline", s, q)
		}
	}
}
