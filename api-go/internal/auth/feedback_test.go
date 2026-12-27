package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/sxntixgo/gokit/audit/sqlaudit"
	"github.com/sxntixgo/gokit/session"
	"github.com/sxntixgo/gokit/session/sqlstore"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/password"
)

func TestFeedback(t *testing.T) {
	t.Setenv("OIDC_ISSUER", "")
	pool := db.New(conformanceDatabase(t))
	defer pool.Close()
	ctx := context.Background()
	sqlDB := stdlib.OpenDBFromPool(pool)
	store := sqlstore.New(sqlDB, sqlstore.Postgres, "sessions")
	trail := sqlaudit.New(sqlDB, sqlstore.Postgres, "audit_events")
	sessions := session.New(session.Config{Store: store, Audit: trail})

	// A stand-in for the todo app: it keeps the fields and the key it was sent.
	var got map[string]string
	var auth string
	todo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		auth = r.Header.Get("Authorization")
		got = map[string]string{}
		for k, v := range r.MultipartForm.Value {
			got[k] = v[0]
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer todo.Close()

	app := func(url, key string) http.Handler {
		rt := httpx.NewRouter()
		Register(rt, pool, sessions, store, trail, nil, "")
		RegisterFeedback(rt, pool, url, key)
		return sessions.Middleware(rt)
	}
	const pass = "a-long-enough-password" // sensitive-ok: made up
	hash, err := password.Hash(pass)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into users (email, handle, display_name, password_hash, role) values
		('ada@example.com', 'ada', 'Ada', $1, 'user'), ('wim@example.com', 'wim', null, $1, 'user')`, hash); err != nil {
		t.Fatal(err)
	}
	off, on := app("", ""), app(" "+todo.URL+"/api/v1/feedback ", "todo_pat_test")
	login := func(name string) []*http.Cookie {
		req := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"email":"`+name+`@example.com","password":"`+pass+`"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		on.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("login %s: %d %s", name, rec.Code, rec.Body)
		}
		return rec.Result().Cookies()
	}
	post := func(h http.Handler, cookies []*http.Cookie) int {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("message", "The quiz never ends")
		_ = mw.WriteField("page", "/courses/go")
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, feedbackPath, &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	enabled := func(h http.Handler) bool {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, feedbackPath, nil))
		var out struct{ Enabled bool }
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out.Enabled
	}
	ada, wim := login("ada"), login("wim")

	// Without FEEDBACK_URL and FEEDBACK_KEY the button stays hidden.
	if enabled(off) {
		t.Error("enabled without a URL and key")
	}
	if code := post(off, ada); code != http.StatusNotFound {
		t.Errorf("POST without set-up: %d", code)
	}

	if !enabled(on) {
		t.Error("not enabled with a URL and key")
	}
	if code := post(on, ada); code != http.StatusCreated {
		t.Fatalf("send: %d", code)
	}
	if auth != "Bearer todo_pat_test" || got["app"] != "learn" || got["sender"] != "Ada <ada@example.com>" ||
		got["message"] != "The quiz never ends" || got["page"] != "/courses/go" {
		t.Errorf("todo got %v with %q", got, auth)
	}
	if code := post(on, wim); code != http.StatusCreated || got["sender"] != "wim@example.com" {
		t.Errorf("no display name: %d %q", code, got["sender"])
	}

	// Nobody signed in, or an account turned off, can't send.
	if code := post(on, nil); code != http.StatusUnauthorized {
		t.Errorf("not signed in: %d", code)
	}
	if _, err := pool.Exec(ctx, `update users set status = 'off' where handle = 'ada'`); err != nil {
		t.Fatal(err)
	}
	if code := post(on, ada); code != http.StatusUnauthorized {
		t.Errorf("account off: %d", code)
	}
}
