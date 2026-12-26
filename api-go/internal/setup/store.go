package setup

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/password"
)

// FailureReason maps bootstrap.ts's BootstrapFailureReason onto its HTTP
// statuses (STATUS_BY_REASON in routes/setup.ts): invalid 400, unauthorized
// 401, conflict 409, gone 410. The message is what the caller sees; these
// carry it unchanged from internal/auth
type FailureReason string

const (
	ReasonInvalid      FailureReason = "invalid"
	ReasonUnauthorized FailureReason = "unauthorized"
	ReasonConflict     FailureReason = "conflict"
	ReasonGone         FailureReason = "gone"
)

// unauthorizedMessage is the ONE thing a wrong setup token is ever told, so
// the cheap pre-check and the atomic claim cannot drift into distinguishable
// answers (bootstrap.ts UNAUTHORIZED_MESSAGE).
const unauthorizedMessage = "Invalid setup token."

const noRowMessage = "instance_state has no row — run migrations before serving requests"

type User struct {
	ID          string  `json:"id"`
	Email       string  `json:"email"`
	Handle      string  `json:"handle"`
	DisplayName *string `json:"displayName"`
	Role        string  `json:"role"`
}

// Status is GET /api/v1/setup: does a row say the instance is claimed? A
// missing row reads as unclaimed, matching the route's rows[0]?.bootstrapped_at.
func Status(ctx context.Context, pool *db.Pool) (bool, error) {
	var bootstrappedAt *time.Time
	err := pool.QueryRow(ctx, `select bootstrapped_at from instance_state where id = 1`).Scan(&bootstrappedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return bootstrappedAt != nil, nil
}

// Claim is bootstrapInstance: pre-check (cheap, so a wrong token never pays
// for Argon2), then the atomic single-row claim that creates both accounts.
// The database decides who wins; this function only reads its verdict. A
// non-nil error is an infrastructure fault (500), never a refused request —
// refusals arrive as (reason, message).
func Claim(ctx context.Context, pool *db.Pool, req Request) (User, FailureReason, string, error) {
	// Cheap read first: bootstrapped? token right? No password hashing for a
	// caller who cannot possibly win — this route is unauthenticated and
	// unthrottled by design (bootstrap.ts's CPU-exhaustion note).
	tokenHash := HashToken(req.SetupToken)
	var (
		preBootstrapped *time.Time
		tokenMatches    bool
	)
	err := pool.QueryRow(ctx,
		`select bootstrapped_at,
		        (setup_token_hash is not null and setup_token_hash = $1) as token_matches
		   from instance_state
		  where id = 1`, tokenHash).Scan(&preBootstrapped, &tokenMatches)
	if err != nil {
		return User{}, "", "", claimRowErr(err)
	}
	if preBootstrapped != nil {
		return User{}, ReasonGone, "This instance has already been set up.", nil
	}
	if !tokenMatches {
		return User{}, ReasonUnauthorized, unauthorizedMessage, nil
	}

	// Hashing happens before the transaction opens: it is by far the slowest
	// step (Argon2id is meant to be), and holding the instance_state row lock
	// across it would serialize every concurrent claimant behind ~100ms of
	// hashing. Two hashes, both real — this is where accounts get credentials.
	adminHash, err := password.Hash(req.Admin.Password)
	if err != nil {
		return User{}, "", "", err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return User{}, "", "", err
	}
	defer tx.Rollback(ctx) // no-op once committed

	// Read the flag BEFORE attempting the claim: this separates "arrived at a
	// closed instance" (410, permanent) from "raced and lost" (409), which are
	// indistinguishable in the database afterwards.
	var beforeBootstrapped *time.Time
	if err := tx.QueryRow(ctx, `select bootstrapped_at from instance_state where id = 1`).Scan(&beforeBootstrapped); err != nil {
		return User{}, "", "", claimRowErr(err)
	}
	if beforeBootstrapped != nil {
		return User{}, ReasonGone, "This instance has already been set up.", nil
	}

	// THE CLAIM. The token hash is part of the predicate, so there is no gap
	// between "the token is right" and "the claim is mine"; exactly one UPDATE
	// can match a bootstrapped_at-is-null row.
	var claimedAt *time.Time
	err = tx.QueryRow(ctx,
		`update instance_state
		    set bootstrapped_at = now(), setup_token_hash = null
		  where id = 1
		    and bootstrapped_at is null
		    and setup_token_hash is not null
		    and setup_token_hash = $1
		  returning bootstrapped_at`, tokenHash).Scan(&claimedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		var after *time.Time
		if err := tx.QueryRow(ctx, `select bootstrapped_at from instance_state where id = 1`).Scan(&after); err != nil {
			return User{}, "", "", claimRowErr(err)
		}
		if after != nil {
			return User{}, ReasonConflict, "Another request claimed this instance first.", nil
		}
		return User{}, ReasonUnauthorized, unauthorizedMessage, nil
	}
	if err != nil {
		return User{}, "", "", err
	}

	admin, err := insertAdmin(ctx, tx, req.Admin, adminHash, req.Timezone)
	if err != nil {
		reason, msg, infra := insertFailure(err)
		return User{}, reason, msg, infra
	}

	meta, _ := json.Marshal(map[string]string{"adminHandle": admin.Handle})
	if _, err := tx.Exec(ctx,
		`insert into audit_log (actor_id, action, target, meta)
		 values ($1, 'instance.bootstrapped', 'instance', $2::jsonb)`,
		admin.ID, string(meta)); err != nil {
		reason, msg, infra := insertFailure(err)
		return User{}, reason, msg, infra
	}

	if err := tx.Commit(ctx); err != nil {
		return User{}, "", "", err
	}

	return admin, "", "", nil
}

func insertAdmin(ctx context.Context, tx pgx.Tx, a Account, hash string, timezone *string) (User, error) {
	var u User
	err := tx.QueryRow(ctx,
		`insert into users (email, handle, password_hash, display_name, timezone, role)
		 values ($1, $2, $3, $4, $5, 'admin')
		 returning id, email, handle, display_name, role`,
		a.Email, a.Handle, hash, a.DisplayName, timezone).
		Scan(&u.ID, &u.Email, &u.Handle, &u.DisplayName, &u.Role)
	return u, err
}

// claimRowErr turns the one structural failure — no instance_state row at all
// — into the same loud error api throws ("run migrations first"); anything
// else passes through as an infrastructure fault.
func claimRowErr(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New(noRowMessage)
	}
	return err
}

// insertFailure maps a unique violation (23505) — an email or handle that
// predates the bootstrap — onto the invalid refusal; every other error stays
// an infrastructure fault. The claim rolls back either way, so the wizard can
// be resubmitted.
func insertFailure(err error) (FailureReason, string, error) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return ReasonInvalid, "That email address or handle is already taken.", nil
	}
	return "", "", err
}
