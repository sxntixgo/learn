package submissions

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

// These are the pure decision functions of routes.go — the shape validators,
// the anchor check and the rubric matcher. Every message pinned here is also
// pinned by e2e-api/submissions.test.ts against the live server; these tests
// exist so a regression names the function that broke, not one HTTP test.

func decode(t *testing.T, s string) any {
	t.Helper()
	var v any
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber() // what httpx.BodyOf does — jsIsInteger/jsFinite rely on it
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode %q: %v", s, err)
	}
	return v
}

func TestInputErrorAcceptsWellFormedAnnotations(t *testing.T) {
	v := decode(t, `[{"blockIndex":0,"startLine":1,"endLine":3,"body":"hi","track":"go"},
                  {"blockIndex":2,"startLine":4,"endLine":4,"body":"x"}]`)
	if got := inputError(v); got != "" {
		t.Fatalf("inputError = %q, want no error", got)
	}
}

func TestInputErrorMessages(t *testing.T) {
	cases := []struct{ name, json, want string }{
		{"not an array", `{"a":1}`, "annotations must be an array of { blockIndex, startLine, endLine, body }."},
		{"null body key (PUT has no ??)", `null`, "annotations must be an array of { blockIndex, startLine, endLine, body }."},
		{"item not object", `[1]`, "annotations[0] must be an object."},
		{"negative blockIndex", `[{"blockIndex":-1,"startLine":1,"endLine":1,"body":"x"}]`, "annotations[0].blockIndex must be a non-negative integer."},
		{"fractional blockIndex", `[{"blockIndex":1.5,"startLine":1,"endLine":1,"body":"x"}]`, "annotations[0].blockIndex must be a non-negative integer."},
		{"zero startLine", `[{"blockIndex":0,"startLine":0,"endLine":1,"body":"x"}]`, "annotations[0].startLine must be an integer of at least 1."},
		{"backwards range", `[{"blockIndex":0,"startLine":4,"endLine":2,"body":"x"}]`, "annotations[0]: endLine (2) is before startLine (4)."},
		{"empty body after trim", `[{"blockIndex":0,"startLine":1,"endLine":1,"body":"  "}]`, "annotations[0].body must be a non-empty string."},
		{"whitespace track", `[{"blockIndex":0,"startLine":1,"endLine":1,"body":"x","track":"  "}]`, "annotations[0].track must be a non-empty string when present."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := inputError(decode(t, c.json)); got != c.want {
				t.Fatalf("inputError(%s) = %q, want %q", c.json, got, c.want)
			}
		})
	}
}

func TestInputErrorBodyLengthUsesUTF16Units(t *testing.T) {
	// JS body.length counts UTF-16 code units: an astral-plane emoji is 2.
	// 5000 emoji = 10000 units (exactly at MAX_BODY_LENGTH, allowed); one more
	// unit tips it over.
	ok := `[{"blockIndex":0,"startLine":1,"endLine":1,"body":"` + strings.Repeat("🙂", 5000) + `"}]`
	if got := inputError(decode(t, ok)); got != "" {
		t.Fatalf("at exactly MAX_BODY_LENGTH UTF-16 units: %q", got)
	}
	over := `[{"blockIndex":0,"startLine":1,"endLine":1,"body":"` + strings.Repeat("🙂", 5000) + `a"}]`
	if got := inputError(decode(t, over)); got != "annotations[0].body exceeds 10000 characters." {
		t.Fatalf("over MAX_BODY_LENGTH: %q", got)
	}
}

func TestInputErrorRejectsMoreThanMaxAnnotations(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("[")
	for i := 0; i < maxAnnotations+1; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`{"blockIndex":0,"startLine":1,"endLine":1,"body":"x"}`)
	}
	sb.WriteString("]")
	if got := inputError(decode(t, sb.String())); got != "A submission may carry at most 500 annotations." {
		t.Fatalf("got %q", got)
	}
}

func TestNormalizeInputTrimsBodyAndTrack(t *testing.T) {
	v := decode(t, `[{"blockIndex":1,"startLine":2,"endLine":3,"body":"  hi  ","track":" go "}]`)
	got := normalizeInput(v)
	if len(got) != 1 {
		t.Fatalf("len = %d", len(got))
	}
	if got[0].body != "hi" || got[0].track == nil || *got[0].track != "go" {
		t.Fatalf("normalizeInput did not trim: %+v", got[0])
	}
}

// ── anchor check ──────────────────────────────────────────────────────────

func TestAnchorErrorAgainstSnapshotBlocks(t *testing.T) {
	blocks := snapshotBlocks(json.RawMessage(`[{"type":"code","source":"a\nb\nc"},{"type":"text"}]`))

	if msg := anchorError(blocks, []anchor{{0, 1, 3}}); msg != "" {
		t.Fatalf("valid anchor refused: %q", msg)
	}
	// Text block / out-of-range index are BOTH "not an annotatable code block".
	for _, a := range []anchor{{1, 1, 1}, {7, 1, 1}} {
		if msg := anchorError(blocks, []anchor{a}); msg != "annotations[0]: block "+jsNum(a.blockIndex)+" of this submission is not an annotatable code block." {
			t.Fatalf("block %v: got %q", a, msg)
		}
	}
	if msg := anchorError(blocks, []anchor{{0, 2, 4}}); msg != "annotations[0]: lines 2-4 fall outside block 0, which has 3 lines." {
		t.Fatalf("out of range: got %q", msg)
	}
}

func TestCodeLineCountDropsTrailingNewline(t *testing.T) {
	if got := codeLineCount("a\nb\nc\n"); got != 3 {
		t.Fatalf("trailing newline counted as a line: %d", got)
	}
	if got := codeLineCount(""); got != 1 { // Math.max(1, …) in TS
		t.Fatalf("empty source: %d", got)
	}
}

// ── grade-call annotations ────────────────────────────────────────────────

func TestGradeAnnotationInputErrorReplyRules(t *testing.T) {
	// A reply that sends an anchor is refused, not silently ignored — and the
	// check fires on KEY PRESENCE (TS compares against undefined), so even
	// "blockIndex": null counts as sent.
	msg := gradeAnnotationInputError(decode(t, `[{"parentId":"p","blockIndex":null,"body":"x"}]`))
	want := "annotations[0] is a reply (parentId set) — blockIndex/startLine/endLine are derived from the annotation it replies to and must not be sent."
	if msg != want {
		t.Fatalf("reply with anchor: got %q", msg)
	}

	// A top-level one MUST carry an anchor.
	msg = gradeAnnotationInputError(decode(t, `[{"body":"x"}]`))
	if msg != "annotations[0].blockIndex must be a non-negative integer (required on a top-level annotation)." {
		t.Fatalf("missing blockIndex: got %q", msg)
	}

	// parentId of the wrong type is its own message.
	msg = gradeAnnotationInputError(decode(t, `[{"parentId":42,"body":"x"}]`))
	if msg != "annotations[0].parentId must be a string or null." {
		t.Fatalf("bad parentId: got %q", msg)
	}

	// A blank parentId is NOT a reply — it falls through to the anchor rules,
	// actually to the parentId error itself (typeof string but trim === "").
	msg = gradeAnnotationInputError(decode(t, `[{"parentId":"  ","blockIndex":0,"startLine":1,"endLine":1,"body":"x"}]`))
	if msg != "annotations[0].parentId must be a string or null." {
		t.Fatalf("blank parentId: got %q", msg)
	}

	// Valid shapes pass.
	msg = gradeAnnotationInputError(decode(t, `[{"parentId":null,"blockIndex":0,"startLine":1,"endLine":2,"body":"x"},
                                            {"parentId":"p","body":"re"}]`))
	if msg != "" {
		t.Fatalf("valid shapes refused: %q", msg)
	}

	msg = gradeAnnotationInputError(decode(t, `{"a":1}`))
	if msg != "annotations must be an array of { parentId?, blockIndex?, startLine?, endLine?, body, track? }." {
		t.Fatalf("not-an-array: got %q", msg)
	}
}

func TestNormalizeGradeAnnotationInputDerivesAnchorsAsNullForReplies(t *testing.T) {
	got := normalizeGradeAnnotationInput(decode(t, `[{"parentId":" p ","body":" re "},{"blockIndex":1,"startLine":2,"endLine":3,"body":"top","track":"go"}]`))
	if got[0].parentID == nil || *got[0].parentID != "p" || got[0].body != "re" {
		t.Fatalf("reply not normalized: %+v", got[0])
	}
	if got[1].parentID != nil || got[1].blockIndex != 1 || got[1].track == nil || *got[1].track != "go" {
		t.Fatalf("top-level not normalized: %+v", got[1])
	}
}

// ── rubric scores ─────────────────────────────────────────────────────────

func TestRubricScoreInputError(t *testing.T) {
	if msg := rubricScoreInputError(decode(t, `{}`)); msg != "rubricScores must be an array of { criterion, points }." {
		t.Fatalf("not-an-array: %q", msg)
	}
	if msg := rubricScoreInputError(decode(t, `[["x"]]`)); msg != "rubricScores[0] must be an object." {
		t.Fatalf("not-object: %q", msg)
	}
	if msg := rubricScoreInputError(decode(t, `[{"criterion":" ","points":1}]`)); msg != "rubricScores[0].criterion must be a non-empty string." {
		t.Fatalf("blank criterion: %q", msg)
	}
	for _, bad := range []string{`"points":"3"`, `"points":-1`, `"points":null`} {
		if msg := rubricScoreInputError(decode(t, `[{"criterion":"a",`+bad+`}]`)); msg != "rubricScores[0].points must be a non-negative number." {
			t.Fatalf("points %s: %q", bad, msg)
		}
	}
	if msg := rubricScoreInputError(decode(t, `[{"criterion":"a","points":0}]`)); msg != "" {
		t.Fatalf("valid rejected: %q", msg)
	}
}

func criteriaFixture() []rubricCriterion {
	return rubricCriteriaOf(json.RawMessage(`[{"type":"text"},{"type":"rubric","criteria":[
    {"name":"Correctness","max":10,"track":"go"},{"name":"Style","max":5}]}]`))
}

func TestRubricCriteriaOfReadsFirstRubricBlock(t *testing.T) {
	c := criteriaFixture()
	if len(c) != 2 || c[0].name != "Correctness" || c[0].max != 10 || c[0].track == nil || *c[0].track != "go" {
		t.Fatalf("criteria = %+v", c)
	}
	if c[1].track != nil {
		t.Fatalf("missing track should be nil, got %q", *c[1].track)
	}
	if got := rubricCriteriaOf(json.RawMessage(`{"not":"an array"}`)); got != nil {
		t.Fatalf("defensive parse must yield no criteria: %+v", got)
	}
}

func TestMatchRubricScores(t *testing.T) {
	c := criteriaFixture()

	rows, msg := matchRubricScores(c, []rubricScoreInput{{"Correctness", 8}, {"Style", 4}})
	if msg != "" || len(rows) != 2 || rows[0].max != 10 || rows[0].track == nil {
		t.Fatalf("valid grading rejected: rows=%+v msg=%q", rows, msg)
	}

	// No rubric at all: empty is fine, anything else is the error.
	if rows, msg := matchRubricScores(nil, nil); msg != "" || len(rows) != 0 {
		t.Fatalf("empty exercise: %+v %q", rows, msg)
	}
	if _, msg := matchRubricScores(nil, []rubricScoreInput{{"X", 1}}); msg != "This exercise has no rubric block; rubricScores must be empty." {
		t.Fatalf("no-rubric: %q", msg)
	}

	if _, msg := matchRubricScores(c, []rubricScoreInput{{"Speed", 1}, {"Correctness", 8}, {"Style", 4}}); msg != `rubricScores: "Speed" is not a criterion declared on this exercise (declared: Correctness, Style).` {
		t.Fatalf("unknown criterion: %q", msg)
	}

	if _, msg := matchRubricScores(c, []rubricScoreInput{{"Style", 1}, {"Style", 2}}); msg != `rubricScores: "Style" is scored twice in the same request.` {
		t.Fatalf("duplicate: %q", msg)
	}

	// The message prints max/points like JS numbers do (no trailing .0).
	if _, msg := matchRubricScores(c, []rubricScoreInput{{"Correctness", 12.5}, {"Style", 4}}); msg != `rubricScores: "Correctness" must score between 0 and 10, got 12.5.` {
		t.Fatalf("over max: %q", msg)
	}

	if _, msg := matchRubricScores(c, []rubricScoreInput{{"Style", 4}}); msg != "rubricScores must cover every declared criterion; missing: Correctness." {
		t.Fatalf("incomplete: %q", msg)
	}
}

func TestJsNumberPrintsLikeJS(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"10", "10"}, {"12.5000", "12.5"}, {"0.6666666666666666", "0.6666666666666666"}, {"-0.5", "-0.5"},
	} {
		if got := jsNumber(tc.in).String(); got != tc.want {
			t.Fatalf("jsNumber(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestJsNumberOrNaNMatchesJS(t *testing.T) {
	if f := jsNumberOrNaN(nil, false); !math.IsNaN(f) { // undefined → NaN: every points > max comparison is then false
		t.Fatalf("absent key must be NaN")
	}
	if f := jsNumberOrNaN(nil, true); f != 0 { // Number(null) === 0
		t.Fatalf("null must be 0, got %v", f)
	}
	if f := jsNumberOrNaN(json.Number("3"), true); f != 3 {
		t.Fatalf("number: %v", f)
	}
}
