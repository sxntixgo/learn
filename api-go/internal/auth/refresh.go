package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/sxntixgo/learn/api-go/internal/db"
)

// The login-side refresh-token helpers (rotate/revoke live in rotate.go).

const refreshTokenBytes = 32

func hashRefreshToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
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
