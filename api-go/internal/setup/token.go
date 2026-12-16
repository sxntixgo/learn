// Package setup is the first-run bootstrap (design §5.2): the one-time token
// printed to stdout at boot, the wizard's request validation, and the atomic
// claim that creates the operator+student pair. Every message here is a wire
// contract — e2e-api/setup.test.ts compares them verbatim against what the
// Fastify routes sent for nine phases.
package setup

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

const setupTokenBytes = 32

// GenerateToken is generateSetupToken: a fresh 256-bit token, base64url so it
// survives copy-paste into the wizard form.
func GenerateToken() string {
	raw := make([]byte, setupTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// HashToken is hashSetupToken: sha-256 hex, deliberately not Argon2 — this is
// a 256-bit random secret, not a human-chosen password (see the comment on
// api/src/auth/setup-token.ts for why that distinction is load-bearing).
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Banner reproduces setup-token.ts's banner exactly, token included: the
// contract harness scrapes "SETUP TOKEN:" from stdout to drive the wizard.
func Banner(token string) string {
	rule := strings.Repeat("=", 72)
	return strings.Join([]string{
		"",
		rule,
		"  THIS INSTANCE HAS NOT BEEN CLAIMED YET.",
		"",
		"  Open /setup and paste this one-time token to create the first",
		"  account (an operator account and its linked student account):",
		"",
		"  SETUP TOKEN: " + token,
		"",
		"  It is stored only as a hash, it is printed only here, and it stops",
		"  working the moment the first account is created. Restart to get a",
		"  new one — that also invalidates this one.",
		rule,
		"",
	}, "\n")
}
