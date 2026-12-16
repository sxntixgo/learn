package auth

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strings"
)

// Mirrors api/src/auth/access-token.ts: the only claims we mint, pinned to
// EdDSA. Verification stays in Node for now; byte-for-byte compatibility is
// what lets it (and any future Go verifier, §4.1) check these.
const (
	AccessTokenTTLSeconds = 15 * 60
	TokenIssuer           = "learn-app"
)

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
