package adminpeople

import "testing"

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
