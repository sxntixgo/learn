package auth

import (
	"strings"
	"testing"
)

// Boot refusals are operator-facing text copied verbatim from the TS module;
// a typo here is a divergence in what an operator reads when their .env line
// is wrong.

func TestParseProfileRateLimitUnset(t *testing.T) {
	for _, raw := range []string{"", "   "} {
		options, warning, err := ParseProfileRateLimit(raw)
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if warning != "" {
			t.Errorf("%q: unexpected warning %q", raw, warning)
		}
		if options.MaxAttempts != 60 || options.Window.Seconds() != 60 {
			t.Errorf("%q: got %+v, want the shipped default of 60/60s", raw, options)
		}
	}
}

func TestParseProfileRateLimitRefusals(t *testing.T) {
	// reason marks the refusals that carry the CANNOT_BE_DISABLED sentence.
	for _, tc := range []struct {
		raw, contains string
		reason        bool
	}{
		{"off", `API_PROFILE_RATE_LIMIT="off" is refused.`, true},
		{"UNLIMITED", `API_PROFILE_RATE_LIMIT="UNLIMITED" is refused.`, true},
		{"-1", "A negative limit does not mean", true},
		{"60.0", `"60.0" is not a whole number`, false},
		{"60/min", `"60/min" is not a whole number`, false},
		{"0", `API_PROFILE_RATE_LIMIT=0 is refused.`, true},
		{"100001", "exceeds the maximum of 100000", true},
		{"99999999999999999999999", "exceeds the maximum of 100000", true},
	} {
		_, _, err := ParseProfileRateLimit(tc.raw)
		if err == nil {
			t.Fatalf("%q was accepted, want a refusal", tc.raw)
		}
		if !strings.Contains(err.Error(), tc.contains) {
			t.Errorf("%q: %q does not contain %q", tc.raw, err.Error(), tc.contains)
		}
		// The "not a whole number" refusal stops at its own fix-it advice;
		// every other one states why the limiter cannot be switched off.
		if tc.reason && !strings.Contains(err.Error(), "There is no way to switch this limiter off") {
			t.Errorf("%q: refusal lost its reason: %q", tc.raw, err.Error())
		}
	}
}

func TestParseProfileRateLimitWarnings(t *testing.T) {
	options, warning, err := ParseProfileRateLimit("2000")
	if err != nil || options.MaxAttempts != 2000 {
		t.Fatalf("2000: %+v %v", options, err)
	}
	for _, want := range []string{"API_PROFILE_RATE_LIMIT=2000 lets a single address read 2000", "33x the default of 60"} {
		if !strings.Contains(warning, want) {
			t.Errorf("loud warning %q missing %q", warning, want)
		}
	}

	_, warning, err = ParseProfileRateLimit("3")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"API_PROFILE_RATE_LIMIT=3 is below 10", "API_TRUST_PROXY"} {
		if !strings.Contains(warning, want) {
			t.Errorf("cramped warning %q missing %q", warning, want)
		}
	}

	// The unremarkable band is silent.
	_, warning, err = ParseProfileRateLimit("600")
	if err != nil || warning != "" {
		t.Errorf("600: warning %q err %v", warning, err)
	}
}

func TestDescribeProfileRateLimit(t *testing.T) {
	options, _, err := ParseProfileRateLimit("3")
	if err != nil {
		t.Fatal(err)
	}
	if got := DescribeProfileRateLimit(options); got != "3 requests per 60s per address, then a 60s lockout" {
		t.Errorf("got %q", got)
	}
}
