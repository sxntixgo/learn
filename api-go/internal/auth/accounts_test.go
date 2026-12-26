package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	pgxstdlib "github.com/jackc/pgx/v5/stdlib"
	"github.com/sxntixgo/gokit/accounts"
	"github.com/sxntixgo/gokit/accounts/accountstest"
	"github.com/sxntixgo/gokit/audit"
	"github.com/sxntixgo/gokit/session"
	"github.com/sxntixgo/gokit/session/sqlstore"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/password"
)

func TestAccountsConformance(t *testing.T) {
	pool := db.New(conformanceDatabase(t))
	defer pool.Close()
	ctx := context.Background()
	accountstest.Conformance(t, func(t *testing.T) (accounts.Store, string, string) {
		var admin, waiting string
		if _, err := pool.Exec(ctx, `delete from users where email is not null; update registration set open = true`); err != nil {
			t.Fatal(err)
		}
		for _, row := range []struct {
			id                   *string
			handle, role, status string
		}{{&admin, "ada", "admin", "active"}, {&waiting, "wim", "user", "waiting"}} {
			if err := pool.QueryRow(ctx, `insert into users (email, handle, role, status) values ($1 || '@example.com', $1, $2, $3) returning id`,
				row.handle, row.role, row.status).Scan(row.id); err != nil {
				t.Fatal(err)
			}
		}
		return Accounts{pool}, admin, waiting
	})
}

// Registering, waiting, being accepted, and the admin's routes, over HTTP.
func TestRegisterAndBeAccepted(t *testing.T) {
	t.Setenv("OIDC_ISSUER", "")
	pool := db.New(conformanceDatabase(t))
	defer pool.Close()
	ctx := context.Background()
	store := sqlstore.New(pgxstdlib.OpenDBFromPool(pool), sqlstore.Postgres, "sessions")
	sessions := session.New(session.Config{Store: store})
	rt := httpx.NewRouter()
	Register(rt, pool, sessions, store, audit.Multi(), nil, "")
	app := sessions.Middleware(rt)

	send := func(method, path, body string, cookies []*http.Cookie) (int, string, []*http.Cookie) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String(), rec.Result().Cookies()
	}
	expect := func(what string, code int, body string, want int, text string) {
		t.Helper()
		if code != want || !strings.Contains(body, text) {
			t.Errorf("%s: %d %s, want %d with %q", what, code, body, want, text)
		}
	}
	const pass = "a-long-enough-password" // sensitive-ok: made up
	account := func(name string) string {
		return `{"email":"` + name + `@example.com","handle":"` + name + `","password":"` + pass + `"}`
	}

	// Nobody could accept them yet.
	code, body, _ := send("GET", "/api/v1/auth/register", "", nil)
	expect("before the setup", code, body, 200, `"open":false`)
	code, body, _ = send("POST", "/api/v1/auth/register", account("wim"), nil)
	expect("registering before the setup", code, body, 403, "has not been set up")

	hash, err := password.Hash(pass)
	if err != nil {
		t.Fatal(err)
	}
	var admin string
	if err := pool.QueryRow(ctx, `insert into users (email, handle, password_hash, role) values ('ada@example.com', 'ada', $1, 'admin') returning id`, hash).Scan(&admin); err != nil {
		t.Fatal(err)
	}
	login := func(name string) (int, string, []*http.Cookie) {
		return send("POST", "/api/v1/auth/login", `{"email":"`+name+`@example.com","password":"`+pass+`"}`, nil)
	}
	code, body, ada := login("ada")
	expect("the admin signs in", code, body, 200, "")

	code, body, _ = send("GET", "/api/v1/auth/register", "", nil)
	expect("after the setup", code, body, 200, `"open":true`)
	code, body, _ = send("POST", "/api/v1/auth/register", `{"email":"wim@example.com"}`, nil)
	expect("half a registration", code, body, 400, "handle is required")
	code, body, cookies := send("POST", "/api/v1/auth/register", account("wim"), nil)
	expect("registering", code, body, 201, `"waiting"`)
	if len(cookies) != 0 {
		t.Error("registering signs somebody in")
	}
	code, body, _ = send("POST", "/api/v1/auth/register", account("wim"), nil)
	expect("registering twice", code, body, 409, "already registered")
	code, body, _ = send("POST", "/api/v1/auth/register", strings.Replace(account("wim"), "wim@", "other@", 1), nil)
	expect("a taken username", code, body, 409, "username is taken")
	code, body, _ = login("wim")
	expect("signing in while waiting", code, body, 403, "accept")
	code, body, _ = send("POST", "/api/v1/auth/login", `{"email":"wim@example.com","password":"wrong"}`, nil)
	if code != http.StatusUnauthorized {
		t.Errorf("a wrong password says something about the account: %d %s", code, body)
	}

	code, body, _ = send("GET", accountsPath, "", ada)
	expect("the admin's list", code, body, 200, "wim@example.com")
	var overview struct {
		Accounts []struct{ ID, Login string }
	}
	if err := json.Unmarshal([]byte(body), &overview); err != nil {
		t.Fatal(err)
	}
	wim := ""
	for _, a := range overview.Accounts {
		if a.Login == "wim@example.com" {
			wim = a.ID
		}
	}
	code, body, _ = send("PATCH", accountsPath+"/"+wim, `{"status":"active"}`, ada)
	expect("accepting", code, body, 200, "")
	code, body, wims := login("wim")
	expect("signing in once accepted", code, body, 200, "")
	code, body, _ = send("GET", accountsPath, "", wims)
	expect("a user asks for the list", code, body, 403, "Forbidden")

	var logged int
	if err := pool.QueryRow(ctx, `select count(*) from audit_log where actor_id = $1`, admin).Scan(&logged); err != nil || logged == 0 {
		t.Errorf("the audit log has %d of the admin's changes (%v)", logged, err)
	}

	code, body, _ = send("PUT", accountsPath+"/registration", `{"open":false}`, ada)
	expect("closing", code, body, 200, `"open":false`)
	code, body, _ = send("POST", "/api/v1/auth/register", account("zoe"), nil)
	expect("registering while closed", code, body, 403, "Nobody can register here")

	// The last admin stays.
	code, body, _ = send("DELETE", "/api/v1/me/account", `{"confirmHandle":"ada"}`, ada)
	expect("the only admin leaves", code, body, 409, "only admin")
	code, body, _ = send("DELETE", accountsPath+"/"+wim, "", ada)
	expect("deleting", code, body, 204, "")
	if code, _, _ := send("GET", "/api/v1/me", "", wims); code != http.StatusForbidden {
		t.Errorf("a deleted account's session: %d, want 403", code)
	}
}
