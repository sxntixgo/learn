package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	pgxstdlib "github.com/jackc/pgx/v5/stdlib"
	"github.com/sxntixgo/gokit/audit"
	"github.com/sxntixgo/gokit/session"
	"github.com/sxntixgo/gokit/session/sqlstore"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/password"
)

// One account that has a password and also signs in at the provider: /me
// offers the password form to the first kind of session and not to the second.
func TestMeKnowsHowTheSessionBegan(t *testing.T) {
	pool := db.New(conformanceDatabase(t))
	defer pool.Close()
	ctx := context.Background()
	hash, err := password.Hash("a-long-enough-password") // sensitive-ok: made up
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err := pool.QueryRow(ctx,
		`insert into users (email, handle, password_hash) values ('erin@example.com', 'erin', $1) returning id`, hash).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into user_roles (user_id, role) values ($1, 'student')`, id); err != nil {
		t.Fatal(err)
	}

	idp := (&fakeIdP{userinfoClaims: map[string]any{"email": "erin@example.com", "email_verified": true, "groups": []string{"learn-users"}}}).serve(t)
	t.Setenv("OIDC_ISSUER", idp.URL)
	t.Setenv("OIDC_CLIENT_ID", testClientID)
	t.Setenv("OIDC_CLIENT_SECRET", testClientSecret)
	t.Setenv("OIDC_REDIRECT_URI", idp.URL+"/callback")
	store := sqlstore.New(pgxstdlib.OpenDBFromPool(pool), sqlstore.Postgres, "sessions")
	sessions := session.New(session.Config{Store: store})
	rt := httpx.NewRouter()
	Register(rt, pool, sessions, store, audit.Multi(), nil, "")
	app := sessions.Middleware(rt)

	send := func(method, path, body string, cookies []*http.Cookie) *http.Response {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec.Result()
	}
	canChange := func(cookies []*http.Cookie) bool {
		t.Helper()
		var me meResponse
		if err := json.NewDecoder(send(http.MethodGet, "/api/v1/me", "", cookies).Body).Decode(&me); err != nil || me.ID != id {
			t.Fatalf("GET /me = %+v, %v", me, err)
		}
		return me.CanChangePassword
	}

	res := send(http.MethodPost, "/api/v1/auth/login", `{"email":"erin@example.com","password":"a-long-enough-password"}`, nil) // sensitive-ok: made up
	if res.StatusCode != http.StatusOK || !canChange(res.Cookies()) {
		t.Errorf("password sign-in: %d, want the password form offered", res.StatusCode)
	}

	res = send(http.MethodGet, "/api/v1/auth/oidc/login", "", nil)
	to, err := url.Parse(res.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	res = send(http.MethodGet, "/api/v1/auth/oidc/callback?code=x&state="+url.QueryEscape(to.Query().Get("state")), "", res.Cookies())
	if res.StatusCode != http.StatusFound || canChange(res.Cookies()) {
		t.Errorf("sign-in at the provider: %d to %s, want no password form", res.StatusCode, res.Header.Get("Location"))
	}
}
