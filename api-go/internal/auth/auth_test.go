package auth

import (
	"strings"
	"testing"
)

// The LoadKeys / SignAccessToken / SetSessionCookies tests retired with the
// JWT era: signing keys, access tokens and hand-rolled cookie serialization no
// longer exist. Session behavior is tested by gokit's sessiontest.Conformance
// against the real store (sessionstore_conformance_test.go).

func TestNormalizeDeviceLabel(t *testing.T) {
	raw := func(s string) any { return s }

	if got := normalizeDeviceLabel(123); got != nil {
		t.Fatal("non-strings label to null")
	}
	if got := normalizeDeviceLabel(raw(" \x00hi\x7f ")); got == nil || *got != "hi" {
		t.Fatalf("control chars stripped then trimmed, got %v", got)
	}
	if got := normalizeDeviceLabel(raw("   ")); got != nil {
		t.Fatal("empty after cleanup is null, not empty string")
	}
	long := strings.Repeat("x", 100)
	if got := normalizeDeviceLabel(raw(long)); got == nil || len(*got) != 64 {
		t.Fatalf("must slice to 64 characters, got %d", len(*got))
	}
	// JS .slice counts UTF-16 units: an astral character is two.
	if got := normalizeDeviceLabel(raw(strings.Repeat("𝔘", 40))); got == nil || *got != strings.Repeat("𝔘", 32) {
		t.Fatalf("astral chars must count as two units, got %d runes", len([]rune(*got)))
	}
}
