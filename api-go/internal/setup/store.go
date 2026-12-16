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
// carry it unchanged from api/src/auth/bootstrap.ts.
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

type insertedUser struct {
	id          string
	email       string
	handle      string
	displayName *string
}

// Outcome is a successful claim: the two accounts, each with its single role.
type Outcome struct {
	Admin   User
	Student User
}

type User struct {
	ID          string   `json:"id"`
	Email       string   `json:"email"`
	Handle      string   `json:"handle"`
	DisplayName *string  `json:"displayName"`
	Roles       []string `json:"roles"`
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
func Claim(ctx context.Context, pool *db.Pool, req Request) (Outcome, FailureReason, string, error) {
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
		return Outcome{}, "", "", claimRowErr(err)
	}
	if preBootstrapped != nil {
		return Outcome{}, ReasonGone, "This instance has already been set up.", nil
	}
	if !tokenMatches {
		return Outcome{}, ReasonUnauthorized, unauthorizedMessage, nil
	}

	// Hashing happens before the transaction opens: it is by far the slowest
	// step (Argon2id is meant to be), and holding the instance_state row lock
	// across it would serialize every concurrent claimant behind ~100ms of
	// hashing. Two hashes, both real — this is where accounts get credentials.
	adminHash, err := password.Hash(req.Admin.Password)
	if err != nil {
		return Outcome{}, "", "", err
	}
	studentHash, err := password.Hash(req.Student.Password)
	if err != nil {
		return Outcome{}, "", "", err
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return Outcome{}, "", "", err
	}
	defer tx.Rollback(ctx) // no-op once committed

	// Read the flag BEFORE attempting the claim: this separates "arrived at a
	// closed instance" (410, permanent) from "raced and lost" (409), which are
	// indistinguishable in the database afterwards.
	var beforeBootstrapped *time.Time
	if err := tx.QueryRow(ctx, `select bootstrapped_at from instance_state where id = 1`).Scan(&beforeBootstrapped); err != nil {
		return Outcome{}, "", "", claimRowErr(err)
	}
	if beforeBootstrapped != nil {
		return Outcome{}, ReasonGone, "This instance has already been set up.", nil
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
			return Outcome{}, "", "", claimRowErr(err)
		}
		if after != nil {
			return Outcome{}, ReasonConflict, "Another request claimed this instance first.", nil
		}
		return Outcome{}, ReasonUnauthorized, unauthorizedMessage, nil
	}
	if err != nil {
		return Outcome{}, "", "", err
	}

	// Student account first: the operator points at it (design §5.1), not the
	// other way round. Real Argon2id hashes ride along — no NULL seam here.
	student, err := insertUser(ctx, tx, req.Student, studentHash, req.Timezone, nil)
	if err != nil {
		reason, msg, infra := insertFailure(err)
		return Outcome{}, reason, msg, infra
	}
	admin, err := insertUser(ctx, tx, req.Admin, adminHash, req.Timezone, &student.id)
	if err != nil {
		reason, msg, infra := insertFailure(err)
		return Outcome{}, reason, msg, infra
	}

	// admin is exclusive (design §5): the operator gets only "admin", the
	// student only "student". The database enforces exclusivity; this is the
	// shape that satisfies it.
	if _, err := tx.Exec(ctx,
		`insert into user_roles (user_id, role) values ($1, $2), ($3, $4)`,
		admin.id, "admin", student.id, "student"); err != nil {
		reason, msg, infra := insertFailure(err)
		return Outcome{}, reason, msg, infra
	}

	meta, _ := json.Marshal(map[string]any{
		"adminHandle":   admin.handle,
		"studentId":     student.id,
		"studentHandle": student.handle,
	})
	if _, err := tx.Exec(ctx,
		`insert into audit_log (actor_id, action, target, meta)
		 values ($1, 'instance.bootstrapped', 'instance', $2::jsonb)`,
		admin.id, string(meta)); err != nil {
		reason, msg, infra := insertFailure(err)
		return Outcome{}, reason, msg, infra
	}

	if err := tx.Commit(ctx); err != nil {
		return Outcome{}, "", "", err
	}

	return Outcome{
		Admin:   User{ID: admin.id, Email: admin.email, Handle: admin.handle, DisplayName: admin.displayName, Roles: []string{"admin"}},
		Student: User{ID: student.id, Email: student.email, Handle: student.handle, DisplayName: student.displayName, Roles: []string{"student"}},
	}, "", "", nil
}

func insertUser(ctx context.Context, tx pgx.Tx, a Account, hash string, timezone, operatorFor *string) (insertedUser, error) {
	var u insertedUser
	err := tx.QueryRow(ctx,
		`insert into users (email, handle, password_hash, display_name, timezone, operator_for)
		 values ($1, $2, $3, $4, $5, $6)
		 returning id, email, handle, display_name`,
		a.Email, a.Handle, hash, a.DisplayName, timezone, operatorFor).
		Scan(&u.id, &u.email, &u.handle, &u.displayName)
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
