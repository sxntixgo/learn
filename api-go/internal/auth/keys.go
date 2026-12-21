// Package auth is the session half of internal/auth: Ed25519 signing keys,
// access-token minting, refresh-token rows, session cookies, the login rate
// limiter and POST /api/v1/auth/login. Verification lives only in Node for
// now — this service mints tokens; the design's point (§4.1) is that a Go
// verifier would need nothing but the public key.
package auth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"log"
	"strings"
)

const (
	PrivateKeyEnv = "AUTH_JWT_PRIVATE_KEY"
	PublicKeyEnv  = "AUTH_JWT_PUBLIC_KEY"
)

// the env-name fragment of keys.ts's CONFIG_ERROR
const configErrorNames = PrivateKeyEnv + "/" + PublicKeyEnv

type Keys struct {
	Private   ed25519.PrivateKey
	Ephemeral bool
}

// LoadKeys is loadSigningKeys: configured PEM (raw or base64-wrapped) wins; a
// misconfigured one STOPS the process rather than quietly downgrading; an
// absent one yields a fresh per-process pair, announced. A hardcoded default
// key would be the silent failure CLAUDE.md forbids — ephemeral is loud.
func LoadKeys(lookupEnv func(string) string) (*Keys, error) {
	configured := strings.TrimSpace(lookupEnv(PrivateKeyEnv))

	if configured == "" {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		log.Print(EphemeralBanner())
		return &Keys{Private: priv, Ephemeral: true}, nil
	}

	block, err := decodePem(configured, configErrorNames, "PRIVATE KEY")
	if err != nil {
		return nil, errors.New(PrivateKeyEnv + " could not be parsed as a private key PEM.")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New(PrivateKeyEnv + " could not be parsed as a private key PEM.")
	}
	priv, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New(PrivateKeyEnv + " must be an Ed25519 key (design §4.1: EdDSA is the contract with a future Go verifier), got another algorithm.")
	}

	// Checked rather than trusted: a public half that does not match means a
	// half-finished rotation, and accepting it would silently reject every
	// token this API mints.
	if configuredPublic := strings.TrimSpace(lookupEnv(PublicKeyEnv)); configuredPublic != "" {
		block, err := decodePem(configuredPublic, configErrorNames, "PUBLIC KEY")
		if err != nil {
			return nil, errors.New(PublicKeyEnv + " could not be parsed as a public key PEM.")
		}
		parsedPublic, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, errors.New(PublicKeyEnv + " could not be parsed as a public key PEM.")
		}
		spkiPub, ok := parsedPublic.(ed25519.PublicKey)
		if !ok || !bytes.Equal(spkiPub, priv.Public().(ed25519.PublicKey)) {
			return nil, errors.New(PublicKeyEnv + " does not match " + PrivateKeyEnv + ".")
		}
	}

	return &Keys{Private: priv}, nil
}

// decodePem accepts a PEM as one line or many (it travels through compose
// files and CI secrets base64-wrapped), and requires the given block type.
func decodePem(raw, envNames, wantType string) (*pem.Block, error) {
	trimmed := strings.TrimSpace(raw)
	candidate := trimmed
	if !strings.Contains(trimmed, "-----BEGIN") {
		decoded, err := base64.StdEncoding.DecodeString(trimmed)
		if err != nil || !strings.Contains(string(decoded), "-----BEGIN") {
			return nil, errors.New(envNames + " could not be parsed: expected a PEM block, or base64 of one.")
		}
		candidate = string(decoded)
	}
	block, _ := pem.Decode([]byte(candidate))
	if block == nil || block.Type != wantType {
		return nil, errors.New(envNames + " could not be parsed: expected a PEM block, or base64 of one.")
	}
	return block, nil
}

func EphemeralBanner() string {
	rule := strings.Repeat("=", 72)
	return "\n" + rule + "\n" +
		"  WARNING: EPHEMERAL TOKEN SIGNING KEY.\n\n" +
		"  No " + PrivateKeyEnv + " is configured, so a throwaway Ed25519 keypair\n" +
		"  was generated for THIS PROCESS ONLY. Every access token it signs\n" +
		"  becomes invalid the moment this process restarts, and a second\n" +
		"  instance of the API would reject the first one's tokens outright.\n\n" +
		"  This is fine for local development and is NOT fine in production.\n" +
		"  Generate a real key and set " + PrivateKeyEnv + ":\n\n" +
		"    openssl genpkey -algorithm ed25519 -out signing.pem\n" +
		`    ` + PrivateKeyEnv + `"="$(cat signing.pem)"      # or base64 -w0 signing.pem\n\n` +
		"  The public half (" + PublicKeyEnv + ") is optional — it is derived from\n" +
		"  the private key — and is all a future Go service needs to verify.\n" +
		rule + "\n"
}
