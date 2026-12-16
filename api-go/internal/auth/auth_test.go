package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func generateConfiguredPEMs(t *testing.T) (privPEM, pubPEM string, priv ed25519.PrivateKey) {
	t.Helper()
	pub, p, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	privDER, _ := x509.MarshalPKCS8PrivateKey(p)
	pubDER, _ := x509.MarshalPKIXPublicKey(pub)
	privPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER}))
	pubPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	return privPEM, pubPEM, p
}

func TestLoadKeysEphemeralWhenUnconfigured(t *testing.T) {
	keys, err := LoadKeys(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if !keys.Ephemeral || len(keys.Private) == 0 {
		t.Fatal("unconfigured must yield a fresh ephemeral pair")
	}
	if !strings.Contains(EphemeralBanner(), "AUTH_JWT_PRIVATE_KEY") {
		t.Fatal("the banner must name the missing variable")
	}
}

func TestLoadKeysAcceptsRawAndBase64PEM(t *testing.T) {
	privPEM, pubPEM, _ := generateConfiguredPEMs(t)

	env := map[string]string{PrivateKeyEnv: privPEM, PublicKeyEnv: pubPEM}
	keys, err := LoadKeys(func(k string) string { return env[k] })
	if err != nil || keys.Ephemeral {
		t.Fatalf("raw PEM must load as configured: %v", err)
	}

	envB64 := map[string]string{
		PrivateKeyEnv: base64.StdEncoding.EncodeToString([]byte(privPEM)),
	}
	keys, err = LoadKeys(func(k string) string { return envB64[k] })
	if err != nil || keys.Ephemeral {
		t.Fatalf("base64-wrapped PEM must load (compose/CI pass secrets as one line): %v", err)
	}
}

func TestLoadKeysRefusesMisconfiguration(t *testing.T) {
	if _, err := LoadKeys(func(k string) string {
		if k == PrivateKeyEnv {
			return "not a key at all"
		}
		return ""
	}); err == nil || !strings.Contains(err.Error(), "AUTH_JWT_PRIVATE_KEY") {
		t.Fatalf("garbage must refuse to boot naming the variable, got %v", err)
	}

	// A public half from a different rotation is a half-finished rotation —
	// accepting it would silently reject every token minted.
	privPEM, _, _ := generateConfiguredPEMs(t)
	_, wrongPub, _ := generateConfiguredPEMs(t)
	env := map[string]string{PrivateKeyEnv: privPEM, PublicKeyEnv: wrongPub}
	if _, err := LoadKeys(func(k string) string { return env[k] }); err == nil ||
		!strings.Contains(err.Error(), "does not match") {
		t.Fatalf("a mismatched public half must refuse to boot, got %v", err)
	}
}

func TestSignAccessTokenIsAJoseVerifiableJWT(t *testing.T) {
	keys, err := LoadKeys(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}

	now := int64(1_750_000_000)
	token, err := SignAccessToken(keys, "11111111-2222-3333-4444-555555555555", []string{"admin", "student"}, AccessTokenTTLSeconds, now)
	if err != nil {
		t.Fatal(err)
	}

	claims, ok := verifyForTest(token, keys.Private.Public().(ed25519.PublicKey))
	if !ok {
		t.Fatal("the token must verify under its own public key")
	}
	if claims.Sub == "" || claims.Iss != "learn-app" || claims.Aud != "learn-app" ||
		claims.Exp != now+AccessTokenTTLSeconds || len(claims.Roles) != 2 {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	// jose serializes claims in setter order; that byte layout is the wire
	// contract a Node verifier sees today. parts[1] is the payload.
	parts := strings.Split(token, ".")
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	want := `{"roles":["admin","student"],"sub":"11111111-2222-3333-4444-555555555555","iat":1750000000,"exp":1750000900,"iss":"learn-app","aud":"learn-app"}`
	if string(payload) != want {
		t.Fatalf("payload bytes drifted:\n got %s\nwant %s", payload, want)
	}

	header, _ := base64.RawURLEncoding.DecodeString(parts[0])
	if h := (map[string]any{}); json.Unmarshal(header, &h) == nil {
		if len(h) != 1 || h["alg"] != "EdDSA" {
			t.Fatalf("header must be exactly {\"alg\":\"EdDSA\"}, got %s", header)
		}
	}
}

func TestSetSessionCookiesAttributes(t *testing.T) {
	w := httptest.NewRecorder()
	now := time.Now()
	SetSessionCookies(w, "at-value", "rt-value", now.Add(30*24*time.Hour), now)

	lines := w.Header().Values("Set-Cookie")
	if len(lines) != 2 {
		t.Fatalf("want two cookies, got %v", lines)
	}
	at, rt := lines[0], lines[1]
	for _, want := range []string{"learn_at=at-value", "Max-Age=900", "Path=/", "HttpOnly", "Secure", "SameSite=Lax"} {
		if !strings.Contains(at, want) {
			t.Fatalf("access cookie missing %q: %s", want, at)
		}
	}
	for _, want := range []string{"learn_rt=rt-value", "Max-Age=2592000", "Path=/api/v1/auth", "HttpOnly", "Secure", "SameSite=Lax"} {
		if !strings.Contains(rt, want) {
			t.Fatalf("refresh cookie missing %q: %s", want, rt)
		}
	}

	// A near-expiry row still yields Max-Age>=1; a beyond-cap one clamps.
	w = httptest.NewRecorder()
	SetSessionCookies(w, "a", "r", now.Add(-time.Hour), now)
	if at := w.Header().Values("Set-Cookie")[0]; !strings.Contains(at, "Max-Age=900") {
		t.Fatalf("access cookie is a fixed TTL regardless of refresh expiry: %s", at)
	}
	line := w.Header().Values("Set-Cookie")[1]
	if !strings.Contains(line, "Max-Age=1;") {
		t.Fatalf("expired row must clamp to 1 second (never a bare delete via Max-Age=0): %s", line)
	}

	w = httptest.NewRecorder()
	SetSessionCookies(w, "a", "r", now.Add(40*24*time.Hour), now)
	line = w.Header().Values("Set-Cookie")[1]
	if !strings.Contains(line, "Max-Age=2592000;") {
		t.Fatalf("refresh Max-Age must cap at 30 days: %s", line)
	}
}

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
