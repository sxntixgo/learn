package auth

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
)

// Mirrors api/src/auth/access-token.ts: the only claims we mint, pinned to
// EdDSA. Verification is byte-for-byte compatible (jose's jwtVerify with
// algorithms ["EdDSA"], issuer/audience "learn-app", clockTolerance 0 and
// requiredClaims sub/exp/iat), which is what lets Node and Go accept each
// other's tokens during the migration (§4.1).
const (
	AccessTokenTTLSeconds = 15 * 60
	TokenIssuer           = "learn-app"
)

// access-token.ts's UUID_PATTERN, case-insensitive as in TS. A subject that
// is not a users.id shape cannot be one, and every downstream query passes
// it as a uuid parameter.
var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// jose's SignJWT serializes claims in SETTER order, so this field order is
// the wire format: roles first (the constructor), then sub/iat/exp/iss/aud.
type accessTokenClaims struct {
	Roles []string `json:"roles"`
	Sub   string   `json:"sub"`
	Iat   int64    `json:"iat"`
	Exp   int64    `json:"exp"`
	Iss   string   `json:"iss"`
	Aud   string   `json:"aud"`
}

// SignAccessToken is signAccessToken: three base64url segments, Ed25519 over
// the signing input. nowUnix is a parameter (not time.Now) so tests can pin
// iat/exp exactly.
func SignAccessToken(keys *Keys, userID string, roles []string, ttlSeconds int64, nowUnix int64) (string, error) {
	header, err := json.Marshal(struct {
		Alg string `json:"alg"`
	}{"EdDSA"})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(accessTokenClaims{
		Roles: roles,
		Sub:   userID,
		Iat:   nowUnix,
		Exp:   nowUnix + ttlSeconds,
		Iss:   TokenIssuer,
		Aud:   TokenIssuer,
	})
	if err != nil {
		return "", err
	}

	b64 := base64.RawURLEncoding
	signingInput := b64.EncodeToString(header) + "." + b64.EncodeToString(payload)
	sig := ed25519.Sign(keys.Private, []byte(signingInput))
	return signingInput + "." + b64.EncodeToString(sig), nil
}

// VerifyAccessToken is verifyAccessToken: null-equivalent for every failure —
// expired, tampered, foreign key, wrong issuer, unparseable — and never a
// panic, because the caller (ResolveActor) turns "no valid token" into an
// anonymous actor rather than an error. The kind of invalidity is deliberately
// not surfaced; nothing downstream may branch on it. nowUnix is a parameter so
// tests can pin expiry exactly.
func VerifyAccessToken(token string, keys *Keys, nowUnix int64) (accessTokenClaims, bool) {
	fail := accessTokenClaims{}
	if token == "" {
		return fail, false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return fail, false
	}
	b64 := base64.RawURLEncoding

	// Pinned before anything else: this is what makes `alg: none` and the
	// HS256-with-the-public-key confusion attack fail at the boundary.
	headerRaw, err := b64.DecodeString(parts[0])
	if err != nil {
		return fail, false
	}
	var header struct {
		Alg string `json:"alg"`
	}
	if json.Unmarshal(headerRaw, &header) != nil || header.Alg != "EdDSA" {
		return fail, false
	}

	sig, err := b64.DecodeString(parts[2])
	if err != nil {
		return fail, false
	}
	pub, ok := keys.Private.Public().(ed25519.PublicKey)
	if !ok || !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), sig) {
		return fail, false
	}

	payloadRaw, err := b64.DecodeString(parts[1])
	if err != nil {
		return fail, false
	}
	var claims map[string]json.RawMessage
	if json.Unmarshal(payloadRaw, &claims) != nil {
		return fail, false
	}

	number := func(key string) (float64, bool) {
		raw, ok := claims[key]
		if !ok {
			return 0, false
		}
		var f float64
		return f, json.Unmarshal(raw, &f) == nil
	}
	// requiredClaims sub/exp/iat; jose rejects a non-numeric exp/iat at parse,
	// so "present and numeric" is the same bar here.
	_, hasIat := number("iat")
	exp, hasExp := number("exp")
	if !hasIat || !hasExp {
		return fail, false
	}
	if exp <= float64(nowUnix) { // clockTolerance: 0
		return fail, false
	}

	strClaim := func(key string) (string, bool) {
		raw, ok := claims[key]
		if !ok {
			return "", false
		}
		var s string
		return s, json.Unmarshal(raw, &s) == nil
	}
	if iss, ok := strClaim("iss"); !ok || iss != TokenIssuer {
		return fail, false
	}
	if aud, ok := strClaim("aud"); !ok || aud != TokenIssuer {
		return fail, false
	}
	sub, ok := strClaim("sub")
	if !ok || !uuidPattern.MatchString(sub) {
		return fail, false
	}

	// The signature proves this API minted the token; the filter makes sure a
	// role string this codebase does not know can never reach Can().
	var roles []string
	var rawRoles []string
	if json.Unmarshal(claims["roles"], &rawRoles) == nil {
		for _, r := range rawRoles {
			switch r {
			case "student", "teacher", "admin":
				roles = append(roles, r)
			}
		}
	}

	return accessTokenClaims{Roles: roles, Sub: sub}, true
}

// VerifyAccessTokenForTest is a test-only check that the tokens we mint are
// real EdDSA JWTs a verifier would accept; production verification stays in
// Node until Go routes read actors.
func verifyForTest(token string, pub ed25519.PublicKey) (accessTokenClaims, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return accessTokenClaims{}, false
	}
	b64 := base64.RawURLEncoding
	signingInput := parts[0] + "." + parts[1]
	sig, err := b64.DecodeString(parts[2])
	if err != nil || !ed25519.Verify(pub, []byte(signingInput), sig) {
		return accessTokenClaims{}, false
	}
	payload, err := b64.DecodeString(parts[1])
	if err != nil {
		return accessTokenClaims{}, false
	}
	var claims accessTokenClaims
	if json.Unmarshal(payload, &claims) != nil {
		return accessTokenClaims{}, false
	}
	return claims, true
}
