package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/sxntixgo/gokit/audit/sqlaudit"
	"github.com/sxntixgo/gokit/feedback/sqlfeedback"
	"github.com/sxntixgo/gokit/session"
	"github.com/sxntixgo/gokit/session/sqlstore"
	"github.com/sxntixgo/gokit/ssoconfig"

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
		RegisterFeedback(rt, pool, FeedbackOptions{URL: url, Key: key})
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

// Settings, Feedback: an admin's address, key and switch win over the environment, and Off is
// enforced by the server.
func TestFeedbackSettings(t *testing.T) {
	t.Setenv("OIDC_ISSUER", "")
	pool := db.New(conformanceDatabase(t))
	defer pool.Close()
	ctx := context.Background()
	sqlDB := stdlib.OpenDBFromPool(pool)
	store := sqlstore.New(sqlDB, sqlstore.Postgres, "sessions")
	trail := sqlaudit.New(sqlDB, sqlstore.Postgres, "audit_events")
	sessions := session.New(session.Config{Store: store, Audit: trail})
	sealer, err := ssoconfig.NewSealer([]byte("feedback-settings-test-secret-0123456789")) // sensitive-ok: test-only
	if err != nil {
		t.Fatal(err)
	}
	settings := sqlfeedback.New(sqlDB, sqlstore.Postgres, "feedback_settings", sealer)

	var keys, lists []string
	todo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		keys, lists = append(keys, r.Header.Get("Authorization")), append(lists, r.FormValue("list"))
		w.WriteHeader(http.StatusCreated)
	}))
	defer todo.Close()
	env := FeedbackOptions{URL: todo.URL + "/api/v1/feedback", Key: "todo_pat_env", List: "From learn", Store: settings, Audit: trail}
	app := func(o FeedbackOptions) http.Handler {
		rt := httpx.NewRouter()
		Register(rt, pool, sessions, store, trail, nil, "")
		RegisterFeedback(rt, pool, o)
		return sessions.Middleware(rt)
	}
	const pass = "a-long-enough-password" // sensitive-ok: made up
	hash, err := password.Hash(pass)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into users (email, handle, display_name, password_hash, role) values
		('root@example.com', 'root', 'Root', $1, 'admin'), ('mo@example.com', 'mo', null, $1, 'user')`, hash); err != nil {
		t.Fatal(err)
	}
	h := app(env)
	call := func(h http.Handler, method, path, body string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		var req *http.Request
		if body == "" {
			req = httptest.NewRequest(method, path, nil)
		} else {
			req = httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	login := func(name string) []*http.Cookie {
		rec := call(h, "POST", "/api/v1/auth/login", `{"email":"`+name+`@example.com","password":"`+pass+`"}`, nil)
		if rec.Code != 200 {
			t.Fatalf("login %s: %d %s", name, rec.Code, rec.Body)
		}
		return rec.Result().Cookies()
	}
	root, mo := login("root"), login("mo")
	view := func(h http.Handler) map[string]any {
		t.Helper()
		rec := call(h, "GET", feedbackSettingsPath, "", root)
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 200 {
			t.Fatalf("GET: %d %s", rec.Code, rec.Body)
		}
		return out
	}
	put := func(h http.Handler, body string) (int, string) {
		rec := call(h, "PUT", feedbackSettingsPath, body, root)
		return rec.Code, rec.Body.String()
	}
	send := func(h http.Handler) int {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("message", "The quiz is cut off")
		_ = mw.Close()
		req := httptest.NewRequest(http.MethodPost, feedbackPath, &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		for _, c := range root {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	if rec := call(h, "GET", feedbackSettingsPath, "", mo); rec.Code != http.StatusForbidden {
		t.Fatalf("not an admin: %d", rec.Code)
	}
	if rec := call(h, "PUT", feedbackSettingsPath, `{"enabled":false}`, mo); rec.Code != http.StatusForbidden {
		t.Fatalf("not an admin PUT: %d", rec.Code)
	}
	if v := view(h); v["source"] != "env" || v["enabled"] != true || v["key_set"] != true || v["available"] != true || v["key"] != nil {
		t.Fatalf("env: %v", v)
	}
	if code := send(h); code != http.StatusCreated || keys[0] != "Bearer todo_pat_env" || lists[0] != "From learn" {
		t.Fatalf("env send: %d %v", code, keys)
	}

	// Off: refused, and still off after a restart.
	if code, body := put(h, `{"enabled":false}`); code != 200 || !strings.Contains(body, `"source":"app"`) {
		t.Fatalf("off: %d %s", code, body)
	}
	if code := send(h); code != http.StatusNotFound || len(keys) != 1 {
		t.Fatalf("sent while off: %d", code)
	}
	h = app(env)
	if v := view(h); v["enabled"] != false || send(h) != http.StatusNotFound {
		t.Fatalf("on again after a restart: %v", v)
	}

	if code, body := put(h, `{"enabled":true,"url":"nope"}`); code != 400 || !strings.Contains(body, "full address") {
		t.Fatalf("bad URL: %d %s", code, body)
	}
	if code, _ := put(h, `{"colour":1}`); code != 400 {
		t.Fatalf("unknown field: %d", code)
	}
	if code, body := put(h, `{"enabled":true,"key":"todo_pat_app","list":"Course bugs"}`); code != 200 || strings.Contains(body, "todo_pat_app") ||
		!strings.Contains(body, `"list":"Course bugs"`) {
		t.Fatalf("on with a new key: %d %s", code, body)
	}
	if code := send(h); code != http.StatusCreated || keys[1] != "Bearer todo_pat_app" || lists[1] != "Course bugs" {
		t.Fatalf("app send: %d %v", code, keys)
	}
	var sealed string
	if err := pool.QueryRow(ctx, `select key_sealed from feedback_settings`).Scan(&sealed); err != nil || strings.Contains(sealed, "todo_pat_app") {
		t.Fatalf("stored key %q (%v)", sealed, err)
	}

	// A failed save, then a table that can't be read: off, and the panel says why.
	if _, err := pool.Exec(ctx, `alter table feedback_settings rename to feedback_settings_away`); err != nil {
		t.Fatal(err)
	}
	if code, _ := put(h, `{"enabled":false}`); code != http.StatusInternalServerError {
		t.Fatalf("failed save: %d", code)
	}
	h = app(env)
	if v := view(h); v["available"] != false || !strings.Contains(v["unavailable_reason"].(string), "migrated") || send(h) != http.StatusNotFound {
		t.Fatalf("unreadable: %v", v)
	}
	if code, _ := put(h, `{"enabled":false}`); code != http.StatusConflict {
		t.Fatalf("save without a store: %d", code)
	}

	// Without APP_SECRET: the environment only, and the panel says so.
	if v := view(app(FeedbackOptions{URL: env.URL, Key: env.Key})); v["available"] != false || !strings.Contains(v["unavailable_reason"].(string), "APP_SECRET") {
		t.Fatalf("no store: %v", v)
	}
}

// The migration is gokit's paste-ready DDL, verbatim.
func TestFeedbackSettingsMigrationIsGokitsSchema(t *testing.T) {
	file, err := os.ReadFile("../migrate/sql/0026_feedback_settings.sql")
	if err != nil {
		t.Fatal(err)
	}
	// 0026 is the schema before the list column; 0027 adds it, so the two are today's Schema.
	before := strings.Replace(sqlfeedback.Schema(sqlstore.Postgres, "feedback_settings"), "\tlist text NOT NULL DEFAULT '',\n", "", 1)
	if !strings.Contains(string(file), before) {
		t.Fatalf("0026 drifted from sqlfeedback.Schema:\n%s", before)
	}
	add, err := os.ReadFile("../migrate/sql/0027_feedback_list.sql")
	if err != nil {
		t.Fatal(err)
	}
	if want := sqlfeedback.AddList("feedback_settings"); !strings.Contains(string(add), want) {
		t.Fatalf("0027 drifted from sqlfeedback.AddList:\n%s", want)
	}
}
