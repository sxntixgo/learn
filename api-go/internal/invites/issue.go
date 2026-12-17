package invites

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/sxntixgo/learn/api-go/internal/db"
)

// Issuing, revoking and refunding invites (design §12). THE DECREMENT IS THE
// GATE, NOT A SIDE EFFECT: `update users set platform_invite_budget =
// platform_invite_budget - 1 where id = $1 and platform_invite_budget > 0`
// inside the issuing transaction — zero rows updated IS the refusal; there is
// no separate check that could disagree with it. Refunds are lazy: an expired
// invite's unit comes back when someone next reads or charges a budget, or
// opens the admin list (RefundExpiredInvites).

type IssueRequest struct {
	IssuerID       string
	Kind           string
	Email          string
	CourseID       *string
	ExpiresAt      time.Time
	CreatesAccount bool
	ConsumesBudget bool
}

type IssuedInvite struct {
	ID             string
	Kind           string
	Email          string
	CourseID       *string
	ExpiresAt      time.Time
	CreatedAt      time.Time
	BudgetConsumed bool
	CreatesAccount bool
	Token          string
}

// IssueInvite issues one invite: charges the budget (when it applies), stores
// the token hash, and writes the audit entry — all in one transaction. A false
// result means the budget hit zero between can() and the decrement.
func IssueInvite(ctx context.Context, pool *db.Pool, req IssueRequest) (*IssuedInvite, error) {
	token := GenerateInviteToken()

	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if req.ConsumesBudget {
		tag, err := tx.Exec(ctx,
			`update users
			    set platform_invite_budget = platform_invite_budget - 1
			  where id = $1 and platform_invite_budget > 0`,
			req.IssuerID)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, nil // budget exhausted — the rolled-back transaction spent nothing
		}
	}

	var (
		id        string
		kind      string
		email     string
		courseID  *string
		expiresAt time.Time
		createdAt time.Time
	)
	err = tx.QueryRow(ctx,
		`insert into invites (kind, issued_by, email, token_hash, course_id, expires_at, budget_consumed, creates_account)
         values ($1, $2, $3, $4, $5, $6, $7, $8)
         returning id, kind, email, course_id, expires_at, created_at`,
		req.Kind, req.IssuerID, req.Email, HashInviteToken(token), req.CourseID, req.ExpiresAt,
		req.ConsumesBudget, req.CreatesAccount).
		Scan(&id, &kind, &email, &courseID, &expiresAt, &createdAt)
	if err != nil {
		return nil, err
	}

	// The token itself is NOT in the meta: an audit log readable by every admin
	// must not be a place invite links can be harvested from.
	meta := map[string]any{
		"kind":           kind,
		"email":          email,
		"courseId":       courseID,
		"expiresAt":      isoMillis(expiresAt),
		"budgetConsumed": req.ConsumesBudget,
		"createsAccount": req.CreatesAccount,
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx,
		`insert into audit_log (actor_id, action, target, meta)
         values ($1, 'invite.issued', $2, $3::jsonb)`,
		req.IssuerID, id, string(metaJSON)); err != nil {
		return nil, err
	}

	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &IssuedInvite{
		ID: id, Kind: kind, Email: email, CourseID: courseID,
		ExpiresAt: expiresAt, CreatedAt: createdAt,
		BudgetConsumed: req.ConsumesBudget, CreatesAccount: req.CreatesAccount,
		Token: token,
	}, nil
}

// RefundExpiredInvites refunds every expired, unaccepted, unrevoked invite
// that took budget — scoped to one issuer, or to everyone when issuerID is
// nil (the admin screen). The two statements are ONE command: the CTE's UPDATE
// marks the rows and the outer UPDATE credits the accounts, so there is no
// window in which an invite is marked refunded but the unit has not come back.
func RefundExpiredInvites(ctx context.Context, q db.Querier, issuerID *string) (int, error) {
	var refunded int64
	err := q.QueryRow(ctx,
		`with expired as (
           update invites
              set refunded_at = now()
            where budget_consumed
              and refunded_at is null
              and accepted_at is null
              and revoked_at is null
              and expires_at <= now()
              and ($1::uuid is null or issued_by = $1::uuid)
            returning issued_by
         ),
         per_issuer as (
           select issued_by, count(*)::int as units from expired where issued_by is not null group by issued_by
         ),
         credited as (
           update users u
              set platform_invite_budget = u.platform_invite_budget + p.units
             from per_issuer p
            where u.id = p.issued_by
           returning p.units
         )
         select coalesce(sum(units), 0) as refunded from credited`,
		issuerID).Scan(&refunded)
	if err != nil {
		return 0, err
	}
	return int(refunded), nil
}

// RemainingBudget is the issuer's budget right now, after any expired invites
// of theirs are refunded. A missing user row reads as 0 (Node's `?? 0`).
func RemainingBudget(ctx context.Context, q db.Querier, issuerID string) (int, error) {
	if _, err := RefundExpiredInvites(ctx, q, &issuerID); err != nil {
		return 0, err
	}
	var budget int
	err := q.QueryRow(ctx, `select platform_invite_budget from users where id = $1`, issuerID).Scan(&budget)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return budget, nil
}

type RevokedResult struct {
	OK       bool
	Refunded bool
}

// RevokeInvite revokes an invite and returns its unit of budget, if it took
// one. scopeToIssuer is the teacher case — enforced HERE in the WHERE clause
// rather than by a read-then-check in the route, so there is no window between
// the two. A non-uuid inviteId fails in Postgres ($1's inferred uuid cast) and
// that error propagates like any other.
func RevokeInvite(ctx context.Context, pool *db.Pool, inviteID, actorID string, scopeToIssuer bool) (*RevokedResult, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var (
		id             string
		email          string
		kind           string
		budgetConsumed bool
		issuedBy       *string
	)
	err = tx.QueryRow(ctx,
		`update invites
		    set revoked_at = now()
		  where id = $1
		    and accepted_at is null
		    and revoked_at is null
		    and ($3 = false or issued_by = $2::uuid)
		  returning id, email, kind, budget_consumed, issued_by`,
		inviteID, actorID, scopeToIssuer).
		Scan(&id, &email, &kind, &budgetConsumed, &issuedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return &RevokedResult{OK: false}, nil
	}
	if err != nil {
		return nil, err
	}

	refunded := false
	if budgetConsumed && issuedBy != nil {
		// Same `where refunded_at is null` idempotence as the expiry sweep: an
		// invite that expired (and was refunded) a moment before being revoked
		// must not pay out twice.
		tag, err := tx.Exec(ctx, `update invites set refunded_at = now() where id = $1 and refunded_at is null`, id)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 1 {
			if _, err = tx.Exec(ctx,
				`update users set platform_invite_budget = platform_invite_budget + 1 where id = $1`, *issuedBy); err != nil {
				return nil, err
			}
			refunded = true
		}
	}

	metaJSON, err := json.Marshal(map[string]any{"kind": kind, "email": email, "refunded": refunded})
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx,
		`insert into audit_log (actor_id, action, target, meta)
         values ($1, 'invite.revoked', $2, $3::jsonb)`,
		actorID, id, string(metaJSON)); err != nil {
		return nil, err
	}

	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &RevokedResult{OK: true, Refunded: refunded}, nil
}

// isoMillis formats an instant the way a JS Date serialises in JSON: always
// UTC, always exactly three fractional digits.
func isoMillis(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}
