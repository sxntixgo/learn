// Package invites is the Go port of the retired Node implementation (token.ts, issue.ts,
// accept.ts) plus the five routes of the retired Node API
//
// Invite tokens (design §12, §13): stored hashed (SHA-256 — these are 256-bit
// random secrets, not human-chosen passwords, so a KDF would buy nothing),
// single-use, expiring, bound to the invited email. The plaintext exists in
// exactly two places: the response to whoever issued the invite, and the link
// they send. It is never stored.
package invites

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

const (
	DefaultInviteTTLDays = 14
	MinInviteTTLDays     = 1
	MaxInviteTTLDays     = 90
	ClaimTokenTTLMinutes = 30
)

// GenerateInviteToken is generateInviteToken: 32 random bytes, base64url
// without padding (URL-safe, so the link needs no percent-encoding).
func GenerateInviteToken() string { return randomBase64URL(32) }

// HashInviteToken is hashInviteToken: hex SHA-256 of the token. Only this is
// ever stored or compared against.
func HashInviteToken(token string) string { return hashHex(token) }

// GenerateClaimToken and HashClaimToken are the continuation secret minted
// when a link is OPENED (the URL token is spent at that moment). Same
// construction, different lifetime — hence its own pair of functions rather
// than reuse of the invite ones.
func GenerateClaimToken() string { return randomBase64URL(32) }

func HashClaimToken(token string) string { return hashHex(token) }

func randomBase64URL(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand failing is a broken platform, not a request error.
		panic("invites: no randomness available: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

func hashHex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
