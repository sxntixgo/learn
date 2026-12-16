package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"time"

	"github.com/sxntixgo/learn/api-go/internal/db"
)

// The two refresh-token operations POST /auth/login needs: supersede the
// device's old sessions, then mint a fresh family. Rotation, reuse detection
// and logout live on the Node side until their routes move.

const refreshTokenBytes = 32

// IssueRefreshToken is issueRefreshToken: 256 random bits presented raw, its
// SHA-256 stored; omitting familyID starts a new family (the coalesce keeps
// that decision in SQL like the original).
func IssueRefreshToken(ctx context.Context, pool *db.Pool, userID string, deviceLabel *string) (token string, expiresAt time.Time, err error) {
	raw := make([]byte, refreshTokenBytes)
	if _, err = rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	expiresAt = time.Now().Add(refreshTTLSeconds * time.Second)

	family := ""
	err = pool.QueryRow(ctx,
		`insert into refresh_tokens (user_id, family_id, token_hash, device_label, expires_at)
     values ($1, coalesce($2::uuid, gen_random_uuid()), $3, $4, $5)
     returning family_id`,
		userID, nil, hashRefreshToken(token), deviceLabel, expiresAt,
	).Scan(&family)
	if err != nil {
		return "", time.Time{}, err
	}
	return token, expiresAt, nil
}

// RevokeDeviceSessions is revokeDeviceSessions: one live family per device,
// so a fresh login supersedes the old session on that device. `is not
// distinct from` keeps a null label matching only other nulls.
func RevokeDeviceSessions(ctx context.Context, pool *db.Pool, userID string, deviceLabel *string) error {
	_, err := pool.Exec(ctx,
		`update refresh_tokens set revoked_at = now()
     where user_id = $1 and device_label is not distinct from $2 and revoked_at is null`,
		userID, deviceLabel)
	return err
}

func hashRefreshToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
