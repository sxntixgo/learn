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
	"github.com/sxntixgo/gokit/accounts"
	"github.com/sxntixgo/gokit/rolemap"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// ssoRolesFromEnv maps the provider's groups to a role: learn-admins and
// learn-users, or what LEARN_SSO_GROUPS says (LEARN_SSO_GROUPS_CLAIM names the
// claim). A malformed value or a role learn does not know stops the server at
// startup rather than refusing everyone at sign-in.
func ssoRolesFromEnv() rolemap.Map {
	m, err := rolemap.FromEnv("learn", os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	if strings.TrimSpace(os.Getenv("LEARN_SSO_GROUPS")) == "" {
		m.Rules = rolemap.Defaults("learn").Rules
	}
	for _, r := range m.Rules {
		if r.Role != policy.RoleUser && r.Role != policy.RoleAdmin {
			log.Fatalf("LEARN_SSO_GROUPS: unknown role %q (want user or admin)", r.Role)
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
// account has this e-mail address: being in a learn group is what lets
// somebody in. An account SSO made gets the role its groups give, every time;
// one made here keeps the role it has. Somebody who registered and still
// waits did not prove the address is theirs, so that account gives way.
func ssoAccount(ctx context.Context, pool *db.Pool, email, username, groupRole string) (userID string, handle *string, role string, status accounts.Status, created bool, err error) {
	fail := func(err error) (string, *string, string, accounts.Status, bool, error) {
		return "", nil, "", "", false, err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	if _, err := tx.Exec(ctx, `delete from users where email = $1 and status = 'waiting'`, email); err != nil {
		return fail(err)
	}
	err = tx.QueryRow(ctx,
		`update users set role = case when sso_managed then $2 else role end where email = $1 returning id, handle, role, status`,
		email, groupRole).Scan(&userID, &handle, &role, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		created, role, status = true, groupRole, accounts.Active
		userID, handle, err = createSSOAccount(ctx, tx, email, username, groupRole)
	}
	if err != nil {
		return fail(err)
	}
	return userID, handle, role, status, created, tx.Commit(ctx)
}

// createSSOAccount gives a taken handle a number.
func createSSOAccount(ctx context.Context, tx pgx.Tx, email, username, role string) (userID string, handle *string, err error) {
	base := handleBase(username)
	for n := 1; n <= 99; n++ {
		h := base
		if n > 1 {
			h = fmt.Sprintf("%s-%d", base, n)
		}
		err = tx.QueryRow(ctx,
			`insert into users (email, handle, display_name, sso_managed, role) values ($1, $2, $3, true, $4)
			 on conflict (handle) do nothing returning id, handle`,
			email, h, nullIfEmpty(strings.TrimSpace(username)), role).Scan(&userID, &handle)
		if !errors.Is(err, pgx.ErrNoRows) {
			return userID, handle, err
		}
	}
	return "", nil, errors.New("sso: no free handle for " + base)
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
