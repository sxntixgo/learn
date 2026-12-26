package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/sxntixgo/gokit/audit"
	"github.com/sxntixgo/gokit/audit/sqlaudit"
	"github.com/sxntixgo/gokit/session"
	"github.com/sxntixgo/gokit/session/sqlstore"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/password"
)

func TestAdminActivityShowsOneTrail(t *testing.T) {
	t.Setenv("OIDC_ISSUER", "")
	pool := db.New(conformanceDatabase(t))
	defer pool.Close()
	ctx := context.Background()
	sqlDB := stdlib.OpenDBFromPool(pool)
	store := sqlstore.New(sqlDB, sqlstore.Postgres, "sessions")
	trail := sqlaudit.New(sqlDB, sqlstore.Postgres, "audit_events")
	sessions := session.New(session.Config{Store: store, Audit: trail})
	rt := httpx.NewRouter()
	Register(rt, pool, sessions, store, trail, nil, "")
	RegisterActivity(rt, pool, trail)
	app := sessions.Middleware(rt)

	const pass = "a-long-enough-password" // sensitive-ok: made up
	hash, err := password.Hash(pass)
	if err != nil {
		t.Fatal(err)
	}
	var admin string
	for _, u := range []struct{ name, role string }{{"ada", "admin"}, {"wim", "user"}} {
		var id string
		if err := pool.QueryRow(ctx, `insert into users (email, handle, display_name, password_hash, role) values ($1 || '@example.com', $1, initcap($1), $2, $3) returning id::text`,
			u.name, hash, u.role).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if u.role == "admin" {
			admin = id
		}
	}
	send := func(method, path, body string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		return rec
	}
	login := func(name string) []*http.Cookie {
		rec := send("POST", "/api/v1/auth/login", `{"email":"`+name+`@example.com","password":"`+pass+`"}`, nil)
		if rec.Code != 200 {
			t.Fatalf("login %s: %d %s", name, rec.Code, rec.Body)
		}
		return rec.Result().Cookies()
	}
	ada, wim := login("ada"), login("wim")

	// learn's own audit_log: a course event reaches the trail (meta as text);
	// a sign-in copy doesn't, gokit has recorded the sign-in already.
	if _, err := pool.Exec(ctx, `insert into audit_log (actor_id, action, target, meta) values
		($1, 'course.shared', 'intro-go', '{"to": "u-2", "courseId": 7, "none": null}'),
		($1, 'auth.login', 'ada', '{}')`, admin); err != nil {
		t.Fatal(err)
	}

	if rec := send("GET", activityPath, "", nil); rec.Code != http.StatusForbidden {
		t.Errorf("anonymous: %d, want 403", rec.Code)
	}
	if rec := send("GET", activityPath, "", wim); rec.Code != http.StatusForbidden {
		t.Errorf("regular user: %d, want 403", rec.Code)
	}
	rec := send("GET", activityPath, "", ada)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin: %d %s", rec.Code, rec.Body)
	}
	var page audit.Page
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	var shared, signedIn int
	for _, e := range page.Events {
		switch {
		case e.Action == "course.shared":
			shared++
			if e.UserName != "Ada (@ada)" || e.Target != "intro-go" || e.Detail["courseId"] != "7" || e.Detail["to"] != "u-2" || e.Detail["none"] != "" {
				t.Errorf("course event = %+v", e)
			}
		case e.Action == "auth.login":
			t.Errorf("auth.login was copied: %+v", e)
		case e.Type == audit.SignInOK && e.UserID == admin:
			signedIn++
		}
	}
	if shared != 1 || signedIn != 1 {
		t.Fatalf("course events %d, admin sign-ins %d, want 1 and 1: %+v", shared, signedIn, page.Events)
	}

	pool.Close() // a broken lookup drops the names, never the page
	if got := userNames(ctx, pool, []string{admin}); len(got) != 0 {
		t.Fatalf("closed pool: %v", got)
	}
}
