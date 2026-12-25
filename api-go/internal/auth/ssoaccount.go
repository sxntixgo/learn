package auth

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sxntixgo/gokit/rolemap"

	"github.com/sxntixgo/learn/api-go/internal/db"
)

// learnRoles is the default groups → role mapping, strongest first.
// LEARN_SSO_GROUPS overrides it, LEARN_SSO_GROUPS_CLAIM the claim name.
var learnRoles = []rolemap.Rule{
	{Group: "learn-admins", Role: "admin"},
	{Group: "learn-teachers", Role: "teacher"},
	{Group: "learn-users", Role: "student"},
}

// ssoRolesFromEnv builds the mapping; a malformed LEARN_SSO_GROUPS or a role
// learn does not know stops the server at startup rather than refusing
// everyone at sign-in.
func ssoRolesFromEnv() rolemap.Map {
	m, err := rolemap.FromEnv("learn", os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	if strings.TrimSpace(os.Getenv("LEARN_SSO_GROUPS")) == "" {
		m.Rules = learnRoles
	}
	for _, r := range m.Rules {
		if !knownRoles[r.Role] {
			log.Fatalf("LEARN_SSO_GROUPS: unknown role %q (want student, teacher or admin)", r.Role)
		}
	}
	return m
}

var handleUnsafe = regexp.MustCompile(`[^a-z0-9_-]+`)

// handleBase turns the provider's username into a valid handle stem
// (^[a-z0-9][a-z0-9_-]{1,30}$), "learner" when nothing usable is left.
func handleBase(username string) string {
	h := handleUnsafe.ReplaceAllString(strings.ToLower(strings.TrimSpace(username)), "-")
	h = strings.TrimLeft(h, "_-")
	if len(h) > 27 { // room for a "-NN" suffix
		h = h[:27]
	}
	h = strings.TrimRight(h, "_-")
	if len(h) < 2 {
		return "learner"
	}
	return h
}

// ssoAccount returns the account an SSO sign-in lands on, creating it when no
// account has this e-mail (membership in a learn group is the invitation).
// Accounts SSO created get exactly the role the groups give, every time;
// invited accounts are left as the app set them. All in one transaction so
// the admin-is-exclusive constraint never sees a half-changed role set.
func ssoAccount(ctx context.Context, pool *db.Pool, email, username, role string) (userID string, handle *string, created bool, err error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return "", nil, false, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	var managed bool
	err = tx.QueryRow(ctx, `select id, handle, sso_managed from users where email = $1 for update`, email).
		Scan(&userID, &handle, &managed)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		base := handleBase(username)
		for n := 1; ; n++ {
			h := base
			if n > 1 {
				h = fmt.Sprintf("%s-%d", base, n)
			}
			if n > 99 {
				return "", nil, false, errors.New("sso: no free handle for " + base)
			}
			_, err = tx.Exec(ctx, `savepoint h`)
			if err != nil {
				return "", nil, false, err
			}
			err = tx.QueryRow(ctx,
				`insert into users (email, handle, display_name, sso_managed) values ($1, $2, $3, true) returning id, handle`,
				email, h, nullIfEmpty(strings.TrimSpace(username))).Scan(&userID, &handle)
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_handle_key" {
				if _, err = tx.Exec(ctx, `rollback to savepoint h`); err != nil {
					return "", nil, false, err
				}
				continue
			}
			if err != nil {
				return "", nil, false, err
			}
			break
		}
		if _, err = tx.Exec(ctx, `insert into user_roles (user_id, role) values ($1, $2)`, userID, role); err != nil {
			return "", nil, false, err
		}
		created = true
	case err != nil:
		return "", nil, false, err
	case managed:
		if _, err = tx.Exec(ctx, `delete from user_roles where user_id = $1 and role <> $2`, userID, role); err != nil {
			return "", nil, false, err
		}
		if _, err = tx.Exec(ctx,
			`insert into user_roles (user_id, role) values ($1, $2) on conflict (user_id, role) do nothing`, userID, role); err != nil {
			return "", nil, false, err
		}
	}
	return userID, handle, created, tx.Commit(ctx)
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
