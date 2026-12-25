package auth

import (
	"context"
	"testing"

	"github.com/sxntixgo/learn/api-go/internal/db"
)

func TestHandleBase(t *testing.T) {
	for in, want := range map[string]string{
		"Santiago":                              "santiago",
		"  ana.maría ":                          "ana-mar-a",
		"_x":                                    "learner",
		"":                                      "learner",
		"a-very-long-username-that-keeps-going": "a-very-long-username-that-k",
		"--ok--":                                "ok",
	} {
		if got := handleBase(in); got != want {
			t.Errorf("handleBase(%q) = %q, want %q", in, got, want)
		}
	}
}

func rolesOf(t *testing.T, pool *db.Pool, userID string) []string {
	t.Helper()
	roles, err := loadRoles(context.Background(), pool, userID)
	if err != nil {
		t.Fatal(err)
	}
	return roles
}

func TestSSOAccountCreatesAndFollowsGroups(t *testing.T) {
	pool := db.New(conformanceDatabase(t))
	defer pool.Close()
	ctx := context.Background()

	id, handle, created, err := ssoAccount(ctx, pool, "dana@example.com", "Dana", "admin")
	if err != nil || !created || handle == nil || *handle != "dana" {
		t.Fatalf("first sign-in: id=%q handle=%v created=%v err=%v", id, handle, created, err)
	}
	if got := rolesOf(t, pool, id); len(got) != 1 || got[0] != "admin" {
		t.Fatalf("roles = %v, want [admin]", got)
	}
	var pw *string
	if err := pool.QueryRow(ctx, `select password_hash from users where id = $1`, id).Scan(&pw); err != nil || pw != nil {
		t.Errorf("an SSO-created account must have no password: %v %v", pw, err)
	}

	// Moved from learn-admins to learn-teachers: admin is exclusive, so the swap must be atomic.
	again, _, created, err := ssoAccount(ctx, pool, "dana@example.com", "Dana", "teacher")
	if err != nil || created || again != id {
		t.Fatalf("second sign-in: id=%q created=%v err=%v", again, created, err)
	}
	if got := rolesOf(t, pool, id); len(got) != 1 || got[0] != "teacher" {
		t.Fatalf("roles after the group change = %v, want [teacher]", got)
	}

	// Same username, another person: the handle gets a suffix.
	other, h2, _, err := ssoAccount(ctx, pool, "dana2@example.com", "dana", "student")
	if err != nil || other == id || h2 == nil || *h2 != "dana-2" {
		t.Fatalf("handle clash: id=%q handle=%v err=%v", other, h2, err)
	}
}

func TestSSOAccountLeavesInvitedAccountsAlone(t *testing.T) {
	pool := db.New(conformanceDatabase(t))
	defer pool.Close()
	ctx := context.Background()
	var id string
	if err := pool.QueryRow(ctx,
		`insert into users (email, handle, password_hash) values ('erin@example.com', 'erin', 'x') returning id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into user_roles (user_id, role) values ($1, 'teacher'), ($1, 'student')`, id); err != nil {
		t.Fatal(err)
	}
	got, _, created, err := ssoAccount(ctx, pool, "erin@example.com", "erin", "student")
	if err != nil || created || got != id {
		t.Fatalf("id=%q created=%v err=%v", got, created, err)
	}
	if roles := rolesOf(t, pool, id); len(roles) != 2 {
		t.Errorf("invited account's roles changed by SSO: %v", roles)
	}
}
