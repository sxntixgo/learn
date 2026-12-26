package auth

import (
	"context"
	"testing"

	"github.com/sxntixgo/gokit/accounts"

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

func TestSSOAccountCreatesAndFollowsGroups(t *testing.T) {
	pool := db.New(conformanceDatabase(t))
	defer pool.Close()
	ctx := context.Background()

	id, handle, role, status, created, err := ssoAccount(ctx, pool, "dana@example.com", "Dana", "admin")
	if err != nil || !created || handle == nil || *handle != "dana" || role != "admin" || status != accounts.Active {
		t.Fatalf("first sign-in: id=%q handle=%v role=%q status=%q created=%v err=%v", id, handle, role, status, created, err)
	}
	var pw *string
	if err := pool.QueryRow(ctx, `select password_hash from users where id = $1`, id).Scan(&pw); err != nil || pw != nil {
		t.Errorf("an SSO-created account must have no password: %v %v", pw, err)
	}

	again, _, role, _, created, err := ssoAccount(ctx, pool, "dana@example.com", "Dana", "user")
	if err != nil || created || again != id || role != "user" {
		t.Fatalf("after the group change: id=%q role=%q created=%v err=%v", again, role, created, err)
	}

	// Same username, another person: the handle gets a suffix.
	other, h2, _, _, _, err := ssoAccount(ctx, pool, "dana2@example.com", "dana", "user")
	if err != nil || other == id || h2 == nil || *h2 != "dana-2" {
		t.Fatalf("handle clash: id=%q handle=%v err=%v", other, h2, err)
	}
}

func TestSSOAccountMeetsAccountsMadeHere(t *testing.T) {
	pool := db.New(conformanceDatabase(t))
	defer pool.Close()
	ctx := context.Background()
	add := func(name, role, status string) (id string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `insert into users (email, handle, password_hash, role, status) values ($1 || '@example.com', $1, 'x', $2, $3) returning id`, name, role, status).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}

	erin := add("erin", "admin", "active")
	if id, _, role, _, created, err := ssoAccount(ctx, pool, "erin@example.com", "erin", "user"); err != nil || created || id != erin || role != "admin" {
		t.Errorf("an account made here keeps its role: id=%q role=%q created=%v err=%v", id, role, created, err)
	}
	fran := add("fran", "user", "off")
	if id, _, _, status, _, err := ssoAccount(ctx, pool, "fran@example.com", "fran", "user"); err != nil || id != fran || status != accounts.Off {
		t.Errorf("an account that is off stays off: id=%q status=%q err=%v", id, status, err)
	}
	// Nobody proved that the address in a registration is theirs.
	gus := add("gus", "user", "waiting")
	if id, _, _, status, created, err := ssoAccount(ctx, pool, "gus@example.com", "gus", "user"); err != nil || !created || id == gus || status != accounts.Active {
		t.Errorf("a waiting account gives way: id=%q status=%q created=%v err=%v", id, status, created, err)
	}
}
