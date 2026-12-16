// Package password reproduces api/src/auth/password.ts byte for byte: the
// same Argon2id parameters, so a hash written by the Node API verifies here
// and vice versa — two servers fronting one database is the whole premise of
// this rewrite. The format is the standard PHC string that @node-rs/argon2
// emits: base64 (not base64url) with padding stripped, which Go's encoding
// does not produce on its own and so is assembled by hand here.
package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// The parameters of design §13, fixed: 19 MiB, two passes, one lane, a
// 32-byte tag and salt. Changing any of them silently invalidates every
// stored hash — @node-rs/argon2 verifies against the parameters embedded in
// each string, so a mismatch here only breaks NEW hashes while old ones keep
// verifying; that asymmetry is why these are constants, not configuration.
const (
	time    = 2
	memory  = 19456 // KiB — argon2's unit
	threads = 1
	keyLen  = 32
	saltLen = 32

	// MaxPasswordLength is MAX_PASSWORD_LENGTH in api/src/auth/password.ts:
	// the cap that keeps hashing cheap on the one unauthenticated endpoint
	// that does expensive work on request input.
	MaxPasswordLength = 200

	// MinPasswordLength is MIN_PASSWORD_LENGTH in api/src/auth/account-fields.ts:
	// what a NEW password (signup, password change) must reach. Login never
	// checks it — an old account may hold a shorter one.
	MinPasswordLength = 12
)

// Hash returns a PHC-encoded Argon2id digest of password under a fresh salt.
func Hash(password string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generating salt: %w", err)
	}
	tag := argon2.IDKey([]byte(password), salt, time, memory, threads, keyLen)
	return "$argon2id$v=19$m=" + strconv.Itoa(memory) + ",t=" + strconv.Itoa(time) + ",p=" + strconv.Itoa(threads) +
		"$" + encodeB64(salt) + "$" + encodeB64(tag), nil
}

// Verify reports whether password matches an encoded hash. Malformed input —
// including a hash written with different algorithm or version — is false,
// mirroring @node-rs/argon2's verify, which resolves false whenever the
// native call throws.
func Verify(password, encoded string) (bool, error) {
	salt, params, tag, err := decode(encoded)
	if err != nil {
		return false, err
	}
	if params.algo != "argon2id" || params.version != 19 {
		return false, fmt.Errorf("unsupported hash %q (want argon2id v19)", encoded)
	}
	candidate := argon2.IDKey([]byte(password), salt, params.time, params.memory, params.threads, uint32(len(tag)))
	return subtle.ConstantTimeCompare(candidate, tag) == 1, nil
}

type params struct {
	algo    string
	version int
	memory  uint32
	time    uint32
	threads uint8
}

func decode(encoded string) ([]byte, params, []byte, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" {
		return nil, params{}, nil, fmt.Errorf("malformed hash %q", encoded)
	}
	var p params
	p.algo = parts[1]
	if _, err := fmt.Sscanf(parts[2], "v=%d", &p.version); err != nil {
		return nil, p, nil, fmt.Errorf("malformed version in %q: %w", encoded, err)
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.memory, &p.time, &p.threads); err != nil {
		return nil, p, nil, fmt.Errorf("malformed parameters in %q: %w", encoded, err)
	}
	salt, err := decodeB64(parts[4])
	if err != nil {
		return nil, p, nil, fmt.Errorf("salt: %w", err)
	}
	tag, err := decodeB64(parts[5])
	if err != nil {
		return nil, p, nil, fmt.Errorf("digest: %w", err)
	}
	if len(salt) == 0 || len(tag) == 0 {
		return nil, p, nil, errors.New("empty salt or digest")
	}
	return salt, p, tag, nil
}

// encodeB64 is the argon2-rs encoding: standard alphabet, padding stripped.
func encodeB64(raw []byte) string {
	return strings.TrimRight(base64.StdEncoding.EncodeToString(raw), "=")
}

func decodeB64(s string) ([]byte, error) {
	if pad := len(s) % 4; pad != 0 {
		s += strings.Repeat("=", 4-pad)
	}
	return base64.StdEncoding.DecodeString(s)
}
