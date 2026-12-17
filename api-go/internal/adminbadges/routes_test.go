package adminbadges

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sxntixgo/learn/api-go/internal/content"
)

// The pure input-handling of routes.go. Every message pinned here is also
// pinned by e2e-api/admin-content.test.ts against the live server; these tests
// exist so a regression names the function that broke, not one HTTP test.

func decodeBody(t *testing.T, s string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber() // what httpx's JSON body parser does
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode %q: %v", s, err)
	}
	obj, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%q is not a JSON object", s)
	}
	return obj
}

func TestBuildBadgeCandidateKeysFollowTheBody(t *testing.T) {
	// Node's conditional spreads: a key the body never names must be ABSENT,
	// because AJV words "missing required" differently from "wrong type".
	got := buildBadgeCandidate(decodeBody(t, `{"slug":"s","criteria":{"type":"lessons_completed","count":5}}`))
	if _, ok := got["title"]; ok {
		t.Errorf("absent title must stay absent: %#v", got)
	}
	if _, ok := got["description"]; ok {
		t.Errorf("absent description must stay absent: %#v", got)
	}
	if _, ok := got["course"]; ok {
		t.Errorf("absent course must stay absent: %#v", got)
	}

	// An explicit null is a VALUE, not an absence (description:null clears it;
	// AJV sees it as the wrong type where only strings are allowed).
	got = buildBadgeCandidate(decodeBody(t, `{"slug":null,"title":"t","course":null,"criteria":null}`))
	if got["title"] != "t" {
		t.Errorf("candidate[title] = %#v, want \"t\"", got["title"])
	}
	for _, k := range []string{"slug", "course", "criteria"} {
		if v, ok := got[k]; !ok || v != nil {
			t.Errorf("candidate[%q] = %#v (present=%v), want explicit null", k, v, ok)
		}
	}

	// UseNumber's json.Number must become a float64 before the validator sees
	// it — that is what JS JSON.parse hands AJV.
	got = buildBadgeCandidate(decodeBody(t, `{"criteria":{"type":"days_elapsed","min":2.5}}`))
	crit, ok := got["criteria"].(map[string]any)
	if !ok {
		t.Fatalf("criteria lost: %#v", got["criteria"])
	}
	if n, ok := crit["min"].(float64); !ok || n != 2.5 {
		t.Errorf("criteria.min = %#v, want float64(2.5)", crit["min"])
	}
}

func TestPlainJSONRoundTripsNumbers(t *testing.T) {
	body := decodeBody(t, `{"a": 3, "b": {"c": [1.5, true, null, "s"]}}`)
	if _, ok := body["a"].(json.Number); !ok {
		t.Fatal("decodeBody should have produced a json.Number")
	}
	out, ok := plainJSON(body).(map[string]any)
	if !ok {
		t.Fatal("plainJSON lost the object")
	}
	if n, ok := out["a"].(float64); !ok || n != 3 {
		t.Errorf("plainJSON number = %#v, want float64(3)", out["a"])
	}
	b, _ := out["b"].(map[string]any)
	list, _ := b["c"].([]any)
	if n, ok := list[0].(float64); !ok || n != 1.5 {
		t.Errorf("nested number = %#v, want float64(1.5)", list[0])
	}
	if list[1] != true || list[2] != nil || list[3] != "s" {
		t.Errorf("non-numbers disturbed: %#v", list)
	}
}

func TestValidationMessageIsTheJoinedWording(t *testing.T) {
	errs := []content.ValidationError{
		{Path: "/criteria/type", Message: `must be equal to one of the allowed values`},
		{Path: "/title", Message: "must be string"},
	}
	got := validationMessage("Invalid badge", errs)
	want := "Invalid badge: /criteria/type must be equal to one of the allowed values; /title must be string"
	if got != want {
		t.Fatalf("validationMessage = %q\nwant              %q", got, want)
	}
}

func TestBadgeToYAMLFragment(t *testing.T) {
	desc := "Five lessons done."
	row := badgeJSON{
		Slug:        "first-steps",
		Title:       "First Steps",
		Description: &desc,
		Source:      "admin",
		Criteria:    json.RawMessage(`{"type": "lessons_completed", "count": 5}`), // jsonb's own text order
		AwardCount:  2,
		CreatedAt:   "2026-01-01T00:00:00.000Z",
		UpdatedAt:   "2026-01-01T00:00:00.000Z",
	}
	got := badgeToYAML(row)
	if got.error != "" {
		t.Fatalf("badgeToYAML error = %q, want none", got.error)
	}
	want := `  - slug: first-steps
    title: First Steps
    description: Five lessons done.
    criteria:
      type: lessons_completed
      count: 5
`
	if got.yaml != want {
		t.Fatalf("fragment:\n%q\nwant:\n%q", got.yaml, want)
	}
}

func TestBadgeToYAMLIncludesCourseAndOmitsNullDescription(t *testing.T) {
	course := "go-course"
	row := badgeJSON{
		Slug:     "scoped",
		Title:    "Scoped",
		Source:   "git",
		Criteria: json.RawMessage(`{"type": "lessons_completed", "count": 1, "course": "go-course"}`),
	}
	row.CourseSlug = &course
	got := badgeToYAML(row)
	if got.error != "" {
		t.Fatalf("badgeToYAML error = %q", got.error)
	}
	if strings.Contains(got.yaml, "description") {
		t.Errorf("null description must not appear:\n%s", got.yaml)
	}
	want := `  - slug: scoped
    title: Scoped
    course: go-course
    criteria:
      type: lessons_completed
      count: 1
      course: go-course
`
	if got.yaml != want {
		t.Fatalf("fragment:\n%q\nwant:\n%q", got.yaml, want)
	}
}

func TestBadgeToYAMLRefusesADefinitionThatStopsValidating(t *testing.T) {
	// The tampered-criteria case of the contract test: export must 422 with
	// the schema's own reason so a paste into the repo would not fail unseen.
	row := badgeJSON{Slug: "broken", Title: "Broken", Criteria: json.RawMessage(`{"type": "bogus"}`)}
	got := badgeToYAML(row)
	prefix := `Badge "broken" does not validate against schemas/badge.schema.json and cannot be exported: `
	if !strings.HasPrefix(got.error, prefix) {
		t.Fatalf("error = %q, want the export-refusal wording", got.error)
	}
	if !strings.Contains(got.error, "/criteria") || got.yaml != "" {
		t.Fatalf("error should carry the schema path and suppress the yaml: %#v", got)
	}
}
