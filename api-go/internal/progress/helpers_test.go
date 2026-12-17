package progress

import (
	"encoding/json"
	"testing"
)

// The three pure decisions in progress.ts: the rounding of GET percent, the
// String() coercion inside `Invalid state: <x>`, and Number.isInteger on a
// JSON number. They are unit-testable without a database precisely because
// they hold no SQL.

func TestProgressPercent(t *testing.T) {
	cases := []struct{ completed, total, want int }{
		{0, 0, 0},   // an empty course is 0%, never NaN
		{0, 5, 0},   //
		{5, 5, 100}, //
		{1, 3, 33},  // Math.round(33.333…)
		{2, 3, 67},  // Math.round(66.666…)
		{1, 8, 13},  // Math.round rounds HALF UP: 12.5 → 13
		{3, 8, 38},  // 37.5 → 38 (JS) — Go's math.Round agrees away from zero
	}
	for _, c := range cases {
		if got := progressPercent(c.completed, c.total); got != c.want {
			t.Errorf("progressPercent(%d,%d) = %d, want %d", c.completed, c.total, got, c.want)
		}
	}
}

func TestJSString(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{nil, "null"},
		{"complete", "complete"},
		{"", ""},
		{json.Number("5"), "5"},
		{json.Number("2.5"), "2.5"},
		{true, "true"},
		{false, "false"},
		{map[string]any{}, "[object Object]"},
		{[]any{json.Number("1"), "b"}, "1,b"}, // String([1,'b']) === '1,b'
	}
	for _, c := range cases {
		if got := jsString(c.in); got != c.want {
			t.Errorf("jsString(%#v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestIsJSSecondsInteger(t *testing.T) {
	cases := []struct {
		in   any
		want bool
	}{
		{json.Number("0"), true},
		{json.Number("120"), true},
		{json.Number("-1"), false},  // < 0
		{json.Number("2.5"), false}, // !Number.isInteger
		{json.Number("1e2"), true},  // Number.isInteger(1e2) is true
		{"3", false},                // a string is not a number
		{nil, false},                // null !== undefined but fails isInteger
		{true, false},               //
		{map[string]any{}, false},   //
	}
	for _, c := range cases {
		if got := isJSSecondsInteger(c.in); got != c.want {
			t.Errorf("isJSSecondsInteger(%#v) = %v, want %v", c.in, got, c.want)
		}
	}
}
