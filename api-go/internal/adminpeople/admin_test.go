package adminpeople

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// clampLimit is the port of admin-people.ts's clampLimit over query strings:
// JS Number() semantics decide between "the default", "clamped to [1,200]" and
// the floor. The contract suite pins limit=0 / limit=-5 / limit= → 1 (Number("")
// is 0, which clamps UP to 1 — it does not fall back to the default), garbage
// → 50 and huge numbers → 200.

func TestClampLimitAbsentFallsBackToDefault(t *testing.T) {
	if got := clampLimit("", false); got != 50 {
		t.Fatalf("absent limit: got %d, want 50", got)
	}
}

func TestClampLimitClampsLowEndUpToOne(t *testing.T) {
	for _, raw := range []string{"1", "0", "-5", "", "   ", "0.4"} {
		if got := clampLimit(raw, true); got != 1 {
			t.Errorf("limit=%q: got %d, want 1 (Number(%q) clamps up, never falls back)", raw, got, raw)
		}
	}
}

func TestClampLimitGarbageAndInfinityFallBack(t *testing.T) {
	for _, raw := range []string{"abc", "5abc", "NaN", "Infinity", "-Infinity"} {
		if got := clampLimit(raw, true); got != 50 {
			t.Errorf("limit=%q: got %d, want the default 50", raw, got)
		}
	}
}

func TestClampLimitFloorsAndCaps(t *testing.T) {
	cases := map[string]int{"7": 7, "7.9": 7, "-0.5": 1, "200": 200, "99999": 200}
	for raw, want := range cases {
		if got := clampLimit(raw, true); got != want {
			t.Errorf("limit=%q: got %d, want %d", raw, got, want)
		}
	}
}

// parseBudget is the port of `typeof budget !== 'number' || !Number.isInteger(
// budget) || budget < 0 || budget > 1000` over decoded JSON (numbers arrive as
// json.Number thanks to UseNumber). The contract pins 400 for 1.5, -1, 1001,
// "ten" and null; the edges 0 and 1000 are legal.

func TestParseBudgetAcceptsWholeNumbersInRange(t *testing.T) {
	for raw, want := range map[string]int{`{"budget": 7}`: 7, `{"budget": 0}`: 0, `{"budget": 1000}`: 1000, `{"budget": 2.0}`: 2} {
		got, ok := parseBudget(decodeBody(t, raw)["budget"])
		if !ok || got != want {
			t.Errorf("body %s: got (%d,%v), want (%d,true)", raw, got, ok, want)
		}
	}
}

func TestParseBudgetRefusesEverythingElse(t *testing.T) {
	for _, raw := range []string{
		`{}`, `{"budget": null}`, `{"budget": 1.5}`, `{"budget": -1}`, `{"budget": 1001}`,
		`{"budget": "ten"}`, `{"budget": true}`, `{"budget": [7]}`, `{"budget": {}}`,
		`{"budget": 1e400}`, `{"budget": 1e-1}`,
	} {
		if got, ok := parseBudget(decodeBody(t, raw)["budget"]); ok {
			t.Errorf("body %s: accepted budget %v, want refusal", raw, got)
		}
	}
}

// Role validation: KNOWN_ROLES from can.ts is exactly student/teacher/admin and
// only as strings; granted must be a real JSON boolean (typeof === 'boolean').

func TestKnownRoleOnlyAcceptsTheThreeStrings(t *testing.T) {
	for _, role := range []string{"student", "teacher", "admin"} {
		if got, ok := knownRole(role); !ok || got != role {
			t.Errorf("knownRole(%q): got (%q,%v)", role, got, ok)
		}
	}
	for _, v := range []any{"wizard", "", "Admin", true, json.Number("1"), nil, []any{"admin"}} {
		if _, ok := knownRole(v); ok {
			t.Errorf("knownRole(%v): accepted, want refusal", v)
		}
	}
}

func TestParseGrantedOnlyAcceptsBooleans(t *testing.T) {
	if got, ok := parseGranted(decodeBody(t, `{"granted": true}`)["granted"]); !ok || !got {
		t.Errorf("true: got (%v,%v)", got, ok)
	}
	if got, ok := parseGranted(decodeBody(t, `{"granted": false}`)["granted"]); !ok || got {
		t.Errorf("false: got (%v,%v)", got, ok)
	}
	for _, raw := range []string{`{}`, `{"granted": null}`, `{"granted": "yes"}`, `{"granted": 1}`, `{"granted": 0}`} {
		if got, ok := parseGranted(decodeBody(t, raw)["granted"]); ok {
			t.Errorf("body %s: accepted granted %v, want refusal", raw, got)
		}
	}
}

// The exclusion-violation translation must fire on pg code 23P01 only — a bad
// uuid (22P02) or a unique violation (23505) still surfaces as the framework's
// own 500, exactly as it does under Node.

func TestIsExclusionViolationOnlyMatches23P01(t *testing.T) {
	if !isExclusionViolation(errWithCode("23P01")) {
		t.Error("23P01: want true")
	}
	for _, code := range []string{"23505", "22P02", ""} {
		if isExclusionViolation(errWithCode(code)) {
			t.Errorf("%s: want false", code)
		}
	}
	if isExclusionViolation(nil) || isExclusionViolation(errors.New("boom")) {
		t.Error("nil/plain error must not read as an exclusion violation")
	}
}

func decodeBody(t *testing.T, raw string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	obj, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("body %s is not an object", raw)
	}
	return obj
}

func errWithCode(code string) error {
	return &pgconn.PgError{Code: code}
}
