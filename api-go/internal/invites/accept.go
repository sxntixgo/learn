package invites

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/password"
)

// Accepting an invite (design §12, §13): one call, one transaction; at the end
// of it either an account exists AND is enrolled AND the invite is spent, or
// none of those things happened. THE CLAIM IS ATOMIC — update ... where every
// terminal condition lives in the WHERE; a second simultaneous acceptance
// blocks on the row lock, re-evaluates against the committed row, matches
// nothing, and rolls back.
//
// TWO SHAPES OF ACCEPTANCE, one gate: creates_account=true registers (the
// issuer paid for it); creates_account=false grants COURSE ACCESS ONLY to an
// account that must already be signed in — a link found in a mailbox may not
// be turned into someone else's enrolment.

const unusableMessage = "This invitation link is not valid. It may have expired, been revoked, or already been used."

type AcceptRequest struct {
	Token       string // "" when absent; ignored if ClaimToken is set
	ClaimToken  string
	Handle      *string
	Password    *string
	DisplayName *string
	Timezone    *string
	ActorID     *string // nil for an anonymous caller
}

type AcceptedAccount struct {
	ID          string
	Email       string
	Handle      *string
	DisplayName *string
	Roles       []string
}

type AcceptResult struct {
	User       AcceptedAccount
	CourseSlug *string
	Enrolled   bool
}

// AcceptFailure carries the status and message Node's reason strings map to:
// unusable 410, registration_required 400, sign_in_required / taken 409.
type AcceptFailure struct {
	Status  int
	Message string
}

func (f *AcceptFailure) Error() string { return f.Message }

func refuse(status int, message string) *AcceptFailure {
	return &AcceptFailure{Status: status, Message: message}
}

// inviteCredential picks which secret identifies the row. A claim beats a URL
// token when both arrive (the claim only exists because the link was already
// opened, at which point the URL token is spent). The match fragments are
// literals chosen here, never interpolated from caller input — the secret
// itself is always parameter $1.
func inviteCredential(req AcceptRequest) (match string, hash string, ok bool) {
	if req.ClaimToken != "" {
		return "claim_token_hash = $1 and claim_expires_at > now()", HashClaimToken(req.ClaimToken), true
	}
	if req.Token != "" {
		// token_consumed_at is null is what makes opening the link spend it.
		return "token_hash = $1 and token_consumed_at is null", HashInviteToken(req.Token), true
	}
	return "", "", false
}

// AcceptInvite claims an invite and, in the same transaction, registers or
// enrols the invitee. Password hashing happens only after a cheap precheck —
// this route is unauthenticated, and hashing first would hand any anonymous
// caller an Argon2id computation per request (design §13). The precheck is NOT
// the authorization; the atomic claim below re-tests every condition under the
// row lock.
func AcceptInvite(ctx context.Context, pool *db.Pool, req AcceptRequest) (*AcceptResult, error) {
	match, hash, ok := inviteCredential(req)
	if !ok {
		return nil, refuse(410, unusableMessage)
	}

	var one int
	err := pool.QueryRow(ctx,
		`select 1 from invites
          where `+match+`
            and accepted_at is null
            and revoked_at is null
            and expires_at > now()`,
		hash).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, refuse(410, unusableMessage)
	}
	if err != nil {
		return nil, err
	}

	// Hashed before the transaction opens: holding the invite's row lock
	// across ~100ms of Argon2id would make a racing acceptance wait for work
	// that is about to be thrown away.
	passwordHash := ""
	if req.Password != nil {
		passwordHash, err = password.Hash(*req.Password)
		if err != nil {
			return nil, err
		}
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var (
		inviteID       string
		kind           string
		email          string
		courseID       *string
		createsAccount bool
		issuedBy       *string
	)
	err = tx.QueryRow(ctx,
		`update invites
		    set accepted_at = now(),
		        -- The claim dies with the acceptance it authorised: a live
		        -- continuation token on a spent invite would be a second
		        -- credential nobody is watching.
		        claim_token_hash = null,
		        claim_expires_at = null
		  where `+match+`
		    and accepted_at is null
		    and revoked_at is null
		    and expires_at > now()
		  returning id, kind, email, course_id, creates_account, issued_by`,
		hash).
		Scan(&inviteID, &kind, &email, &courseID, &createsAccount, &issuedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, refuse(410, unusableMessage)
	}
	if err != nil {
		return nil, err
	}

	var existingUserID *string
	err = tx.QueryRow(ctx, `select id from users where email = $1`, email).Scan(&existingUserID)
	if errors.Is(err, pgx.ErrNoRows) {
		existingUserID = nil
	} else if err != nil {
		return nil, err
	}

	userID := ""
	account := AcceptedAccount{}

	if createsAccount && existingUserID == nil {
		if req.Handle == nil || req.Password == nil {
			return nil, refuse(400, "Choose a handle and a password to accept this invitation.")
		}
		var (
			userEmail   string
			handle      string
			displayName *string
		)
		err = tx.QueryRow(ctx,
			`insert into users (email, handle, password_hash, display_name, timezone)
             values ($1, $2, $3, $4, $5)
             returning id, email, handle, display_name`,
			email, *req.Handle, passwordHash, req.DisplayName, req.Timezone).
			Scan(&userID, &userEmail, &handle, &displayName)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			// The handle (or the email, if an account appeared underneath us)
			// is taken. The claim rolled back with everything else, so the
			// invitee can try again with another handle.
			return nil, refuse(409, "That handle is already taken.")
		}
		if err != nil {
			return nil, err
		}
		account = AcceptedAccount{ID: userID, Email: userEmail, Handle: &handle, DisplayName: displayName, Roles: []string{"student"}}

		// §5: roles are a set, and an invited account is a STUDENT. Granting
		// teacher or admin is role:assign, an admin action with its own route
		// and audit entry.
		if _, err = tx.Exec(ctx, `insert into user_roles (user_id, role) values ($1, $2)`, userID, "student"); err != nil {
			return nil, err
		}
	} else {
		if existingUserID == nil || req.ActorID == nil || *req.ActorID != *existingUserID {
			return nil, refuse(409,
				"This invitation is for "+email+", which already has an account. Sign in as that account to accept it.")
		}
		userID = *existingUserID
		var (
			userEmail   string
			handle      *string
			displayName *string
		)
		err = tx.QueryRow(ctx, `select id, email, handle, display_name from users where id = $1`, userID).
			Scan(&account.ID, &userEmail, &handle, &displayName)
		if err != nil {
			return nil, err
		}
		roles, err := tx.Query(ctx, `select role from user_roles where user_id = $1 order by role`, userID)
		if err != nil {
			return nil, err
		}
		defer roles.Close()
		account.Email = userEmail
		account.Handle = handle
		account.DisplayName = displayName
		account.Roles = []string{}
		for roles.Next() {
			var role string
			if err = roles.Scan(&role); err != nil {
				return nil, err
			}
			account.Roles = append(account.Roles, role)
		}
		if err = roles.Err(); err != nil {
			return nil, err
		}
	}

	courseSlug := (*string)(nil)
	enrolled := false
	if courseID != nil {
		// The enrolment half of "one link registers AND enrols". on conflict
		// rather than a plain insert because a withdrawn enrolment must come
		// back as the same row (migration 0009).
		if _, err = tx.Exec(ctx,
			`insert into enrollments (user_id, course_id, status)
             values ($1, $2, 'active')
             on conflict (user_id, course_id) do update set status = 'active', updated_at = now()`,
			userID, *courseID); err != nil {
			return nil, err
		}
		var slug string
		err = tx.QueryRow(ctx, `select slug from courses where id = $1`, *courseID).Scan(&slug)
		if errors.Is(err, pgx.ErrNoRows) {
			slug = ""
		} else if err != nil {
			return nil, err
		}
		if slug != "" {
			courseSlug = &slug
		}
		enrolled = true
	}

	metaJSON, err := json.Marshal(map[string]any{
		"kind":           kind,
		"email":          email,
		"issuedBy":       issuedBy,
		"courseSlug":     courseSlug,
		"createdAccount": createsAccount && existingUserID == nil,
	})
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx,
		`insert into audit_log (actor_id, action, target, meta)
         values ($1, 'invite.accepted', $2, $3::jsonb)`,
		userID, inviteID, string(metaJSON)); err != nil {
		return nil, err
	}

	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &AcceptResult{User: account, CourseSlug: courseSlug, Enrolled: enrolled}, nil
}
