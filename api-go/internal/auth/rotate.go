package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sxntixgo/learn/api-go/internal/db"
)

// The rotation side of refresh-token.ts: the FOR UPDATE transaction with its
// check order (revoked → used → expired), family reuse detection, and the
// three revoke helpers. routes/auth.ts's refresh/logout/logout-all handlers
// live in session_routes.go; this file is only what they call.

// qExecer is the query surface both *db.Pool and pgx.Tx satisfy — the seam
// that lets one helper run inside a rotation transaction or on the pool.
type qExecer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// IssueRefreshToken is issueRefreshToken: 256 random bits presented raw, its
// SHA-256 stored; omitting familyID starts a new family (the coalesce keeps
// that decision in SQL like the original).
func IssueRefreshToken(ctx context.Context, pool *db.Pool, userID string, deviceLabel *string) (token string, expiresAt time.Time, err error) {
	return issueRefreshTokenIn(ctx, pool, userID, nil, deviceLabel)
}

func issueRefreshTokenIn(ctx context.Context, q qExecer, userID string, familyID *string, deviceLabel *string) (string, time.Time, error) {
	raw := make([]byte, refreshTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	expiresAt := time.Now().Add(refreshTTLSeconds * time.Second)

	var family string
	err := q.QueryRow(ctx,
		`insert into refresh_tokens (user_id, family_id, token_hash, device_label, expires_at)
     values ($1, coalesce($2::uuid, gen_random_uuid()), $3, $4, $5)
     returning family_id`,
		userID, familyID, hashRefreshToken(token), deviceLabel, expiresAt,
	).Scan(&family)
	if err != nil {
		return "", time.Time{}, err
	}
	return token, expiresAt, nil
}

// revokeFamilyTx revokes every unrevoked token in a family and reports how
// many rows died. Idempotent — re-entering with a dead family returns 0,
// which is what lets the reuse path run twice without rewriting timestamps.
func revokeFamilyTx(ctx context.Context, q qExecer, familyID string) (int, error) {
	tag, err := q.Exec(ctx,
		`update refresh_tokens set revoked_at = now() where family_id = $1 and revoked_at is null`, familyID)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// rotationReason mirrors RotationResult's failure reasons; ok is result == rotateOK.
type rotationReason int

const (
	rotateOK rotationReason = iota
	reasonUnknown
	reasonRevoked // only ever a rollback — the route treats it like unknown
	reasonReuse
	reasonExpired
)

// rotateRefreshToken exchanges a presented token for a fresh one, or detects
// that it was already spent and revokes the whole family. The FOR UPDATE lock
// is the entire concurrency story: a second presentation blocks on it and
// then re-reads used_at AFTER the first transaction commits, taking the reuse
// branch rather than racing past it.
func rotateRefreshToken(ctx context.Context, pool *db.Pool, presented string) (rotationReason, string, string, time.Time, *string, error) {
	var userID, token string
	var expiresAt time.Time
	var deviceLabel *string

	if presented == "" {
		return reasonUnknown, "", "", time.Time{}, nil, nil
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return reasonUnknown, "", "", time.Time{}, nil, err
	}
	defer tx.Rollback(ctx) // no-op after Commit; the TS finally's rollback-on-throw

	var rowID string
	var familyID string
	var usedAt, revokedAt *time.Time
	err = tx.QueryRow(ctx,
		`select id, user_id, family_id, device_label, expires_at, used_at, revoked_at
         from refresh_tokens
        where token_hash = $1
          for update`,
		hashRefreshToken(presented),
	).Scan(&rowID, &userID, &familyID, &deviceLabel, &expiresAt, &usedAt, &revokedAt)
	if err == pgx.ErrNoRows {
		return reasonUnknown, "", "", time.Time{}, nil, nil // rollback only: nothing to commit
	}
	if err != nil {
		return reasonUnknown, "", "", time.Time{}, nil, err
	}

	// Order matters — revoked is checked before used. A spent AND revoked
	// token's family already died; re-entering reuse would rewrite timestamps
	// and duplicate the audit row on every retry of a dead session.
	if revokedAt != nil {
		return reasonRevoked, "", "", time.Time{}, nil, nil
	}

	if usedAt != nil {
		// Reuse detected: the whole family goes, with an audit trail.
		revoked, err := revokeFamilyTx(ctx, tx, familyID)
		if err != nil {
			return reasonUnknown, "", "", time.Time{}, nil, err
		}
		if _, err := tx.Exec(ctx,
			`insert into audit_log (actor_id, action, target, meta)
         values ($1, 'auth.refresh_reuse_detected', $2, $3::jsonb)`,
			userID, familyID, reuseMeta(familyID, revoked, deviceLabel)); err != nil {
			return reasonUnknown, "", "", time.Time{}, nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return reasonUnknown, "", "", time.Time{}, nil, err
		}
		return reasonReuse, "", "", time.Time{}, nil, nil
	}

	if !expiresAt.After(time.Now()) {
		// Closed out rather than refused: a token left unused past expiry must
		// not later be replayed into the reuse path to kill a healthy family.
		if _, err := revokeFamilyTx(ctx, tx, familyID); err != nil {
			return reasonUnknown, "", "", time.Time{}, nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return reasonUnknown, "", "", time.Time{}, nil, err
		}
		return reasonExpired, "", "", time.Time{}, nil, nil
	}

	// `and used_at is null` again: belt to the FOR UPDATE's braces. Zero rows
	// here means something spent the token in between — read it as a replay.
	tag, err := tx.Exec(ctx, `update refresh_tokens set used_at = now() where id = $1 and used_at is null`, rowID)
	if err != nil {
		return reasonUnknown, "", "", time.Time{}, nil, err
	}
	if tag.RowsAffected() == 0 {
		if _, err := revokeFamilyTx(ctx, tx, familyID); err != nil {
			return reasonUnknown, "", "", time.Time{}, nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return reasonUnknown, "", "", time.Time{}, nil, err
		}
		return reasonReuse, "", "", time.Time{}, nil, nil
	}

	token, expiresAt, err = issueRefreshTokenIn(ctx, tx, userID, &familyID, deviceLabel)
	if err != nil {
		return reasonUnknown, "", "", time.Time{}, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return reasonUnknown, "", "", time.Time{}, nil, err
	}
	return rotateOK, userID, token, expiresAt, deviceLabel, nil
}

// reuseMeta is the JSON.stringify'd audit meta of the reuse branch: key order
// included, since that is what lands in the jsonb column — so it marshals a
// struct (field order is output order) rather than hand-built JSON.
func reuseMeta(familyID string, revoked int, deviceLabel *string) string {
	raw, err := json.Marshal(struct {
		FamilyID    string  `json:"familyId"`
		Revoked     int     `json:"revoked"`
		DeviceLabel *string `json:"deviceLabel"`
	}{familyID, revoked, deviceLabel})
	if err != nil { // struct of string/int/*string: cannot fail
		panic(err)
	}
	return string(raw)
}

// revokeSession is logout's per-device kill: find the family, revoke it.
func revokeSession(ctx context.Context, q qExecer, presented string) (bool, error) {
	if presented == "" {
		return false, nil
	}
	var familyID string
	err := q.QueryRow(ctx, `select family_id from refresh_tokens where token_hash = $1`,
		hashRefreshToken(presented)).Scan(&familyID)
	if err == pgx.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = revokeFamilyTx(ctx, q, familyID)
	return err == nil, err
}

// revokeAllForUser is logout-all: every device. Returns families revoked.
func revokeAllForUser(ctx context.Context, q qExecer, userID string) (int, error) {
	var n int
	err := q.QueryRow(ctx,
		`with killed as (
       update refresh_tokens set revoked_at = now()
        where user_id = $1 and revoked_at is null
        returning family_id
     )
     select count(distinct family_id)::int from killed`,
		userID).Scan(&n)
	return n, err
}
