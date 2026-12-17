package invites

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The token is the only credential an anonymous invitee ever holds; its
// construction (32 random bytes, base64url without padding) and its storage
// form (hex SHA-256 — these are high-entropy secrets, not passwords) are the
// two facts the whole §13 design rests on.

func TestHashInviteTokenIsHexSha256(t *testing.T) {
	// The SHA-256 of "abc", from an independent source: if a refactor ever
	// swaps the digest, this pins it back.
	const want = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if got := HashInviteToken("abc"); got != want {
		t.Errorf("HashInviteToken(\"abc\") = %s, want %s", got, want)
	}
	// Claim tokens hash with the same construction — one table of hashes is
	// already a hazard (a claim can never be replayed as an invite token only
	// because both are 256-bit random); diverging digests would not fix that.
	if got := HashClaimToken("abc"); got != want {
		t.Errorf("HashClaimToken(\"abc\") = %s, want the same hex SHA-256", got)
	}
}

func TestGenerateInviteTokenShape(t *testing.T) {
	token := GenerateInviteToken()
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		t.Fatalf("token is not base64url without padding: %v", err)
	}
	if len(raw) != 32 {
		t.Errorf("token decodes to %d bytes, want 32", len(raw))
	}
	// URL-safe matters: the token goes into a link that must not be
	// percent-encoded (+ or / would break it).
	if strings.ContainsAny(token, "+/=") {
		t.Errorf("token is not URL-safe: %s", token)
	}
	if GenerateInviteToken() == token {
		t.Error("two generated tokens are identical — the generator is not random")
	}
}

func TestInviteStatusIsDerivedFromTimestamps(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time {
		v := now.Add(d)
		return &v
	}

	cases := []struct {
		name string
		row  inviteRow
		want string
	}{
		{"pending", inviteRow{expiresAt: now.Add(time.Hour)}, "pending"},
		// expires_at <= now reads as expired — NOT strictly before.
		{"expired at the boundary", inviteRow{expiresAt: now}, "expired"},
		// accepted and revoked outrank expiry: a link used before it died, or
		// pulled while still valid, is not "expired".
		{"accepted beats expired", inviteRow{acceptedAt: at(-time.Hour), expiresAt: now.Add(-time.Minute)}, "accepted"},
		{"revoked beats expired", inviteRow{revokedAt: at(-time.Hour), expiresAt: now.Add(-time.Minute)}, "revoked"},
		{"accepted beats revoked", inviteRow{acceptedAt: at(-2 * time.Hour), revokedAt: at(-time.Hour), expiresAt: now.Add(time.Hour)}, "accepted"},
	}
	for _, tc := range cases {
		if got := statusOf(tc.row, now); got != tc.want {
			t.Errorf("%s: statusOf = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestClampLimitMatchesJSCoercion(t *testing.T) {
	cases := []struct {
		raw     string
		present bool
		want    int
	}{
		{"", false, 50},        // absent: the default
		{"7", true, 7},         //
		{"2.7", true, 2},       // Math.floor, not rounding
		{"0", true, 1},         // clamped up to 1
		{"-5", true, 1},        // floor(-5) = -5 -> 1
		{"9999", true, 200},    // clamped down to the max
		{"abc", true, 50},      // Number("abc") is NaN -> default
		{"Infinity", true, 50}, // not finite -> default
		{"inf", true, 50},      // Go parses this; JS does not. Both end at the default.
		{"", true, 1},          // Number("") === 0 -> clamped up to 1, NOT the default
		{" 4 ", true, 4},       // surrounding whitespace survives Number()
	}
	for _, tc := range cases {
		if got := clampLimit(tc.raw, tc.present); got != tc.want {
			t.Errorf("clampLimit(%q, %v) = %d, want %d", tc.raw, tc.present, got, tc.want)
		}
	}
}

func TestExpiresInDaysAcceptsNumericStringsRejectsTheRest(t *testing.T) {
	accepted := []any{"30", "7", json.Number("14"), json.Number("90")}
	for _, raw := range accepted {
		n := toNumber(raw)
		if math.IsNaN(n) || n != math.Trunc(n) || n < MinInviteTTLDays || n > MaxInviteTTLDays {
			t.Errorf("expiresInDays %v must be accepted", raw)
		}
	}
	// Node's Number(true) is 1 — a boolean true really does set a 1-day ttl.
	// Pinned because it falls out of the same coercion, not of intent.
	if n := toNumber(true); n != 1 {
		t.Errorf("toNumber(true) = %v, want 1 (JS coerces booleans)", n)
	}
	rejected := []any{"abc", "0.5", false, map[string]any{}, "91", "0", "-3", json.Number("2.5")}
	for _, raw := range rejected {
		n := toNumber(raw)
		if !math.IsNaN(n) && n == math.Trunc(n) && n >= MinInviteTTLDays && n <= MaxInviteTTLDays {
			t.Errorf("expiresInDays %v must be rejected", raw)
		}
	}
}

func TestHandlePasswordEmailAndTimezoneRules(t *testing.T) {
	if _, msg := parseHandle("Admin", ""); msg == "" {
		t.Error(`"admin" is a reserved handle even capitalised (normalize runs first)`)
	}
	if got, msg := parseHandle("  Ada_L2 ", "account"); msg != "" || got != "ada_l2" {
		t.Errorf("parseHandle normalizes: got %q (%q)", got, msg)
	}
	if _, msg := parseHandle("a", "account"); !strings.Contains(msg, "must be 2-31 characters") {
		t.Errorf("short handle message = %q", msg)
	}
	// Passwords are length-checked only — never trimmed or normalized.
	if got, msg := parsePassword("Abcdefghij!k", "account"); msg != "" || got != "Abcdefghij!k" {
		t.Errorf("12-char password must pass unchanged: %q (%q)", got, msg)
	}
	if _, msg := parsePassword(strings.Repeat("a", 11), "account"); !strings.Contains(msg, "at least 12") {
		t.Errorf("short password message = %q", msg)
	}
	if _, msg := parsePassword(strings.Repeat("a", 201), "account"); !strings.Contains(msg, "at most 200") {
		t.Errorf("long password message = %q", msg)
	}
	if !emailPattern.MatchString("ada@example.com") || emailPattern.MatchString("ada@example") {
		t.Error("EMAIL_PATTERN drifted")
	}
	// The timezone rule that LoadLocation alone gets wrong: "" resolves to the
	// server's Local zone, which is not an IANA name written by a client.
	for _, tz := range []string{"", "Local", "+05:00", "Not/AZone"} {
		if isValidTimeZone(tz) {
			t.Errorf("%q must not be accepted as a timezone", tz)
		}
	}
	for _, tz := range []string{"UTC", "America/Denver", "Europe/Madrid"} {
		if !isValidTimeZone(tz) {
			t.Errorf("%q must be accepted as a timezone", tz)
		}
	}
}

func TestHeaderReadingMatchesNodeJoining(t *testing.T) {
	// Node hands over repeated headers joined by "," (arrays are set-cookie
	// only), so the lookup sees "a,b" — a value matching no hash. Go's
	// Header.Get would silently take just the first; headerValue must not.
	req := &http.Request{Header: http.Header{"X-Invite-Token": []string{"a", "b"}, "X-Invite-Claim": []string{"  t  "}}}
	if got := headerValue(req, "X-Invite-Token"); got != "a,b" {
		t.Errorf("repeated headers read as %q, want \"a,b\" (joined)", got)
	}
	if got := headerValue(req, "X-Invite-Claim"); got != "t" {
		t.Errorf("single header = %q, want trimmed", got)
	}
	if got := headerValue(req, "X-Absent"); got != "" {
		t.Errorf("absent header = %q, want empty", got)
	}
}
