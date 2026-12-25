package webui

import (
	"bufio"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sxntixgo/learn/api-go/internal/httpx"
)

func testHandler(t *testing.T, rt *httpx.Router) http.Handler {
	t.Helper()
	_, build := testBuild(t)
	return New(build, rt)
}

// --- /auth/sso/login and /auth/sso/callback ---------------------------------

func TestSsoRelayRescopesCookiesAndForwardsContext(t *testing.T) {
	var gotQuery, gotCookie, gotXff string
	rt := httpx.NewRouter()
	upstream := func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		gotCookie = r.Header.Get("Cookie")
		gotXff = r.Header.Get("X-Forwarded-For")
		// What api-go/internal/auth/oidc.go actually answers: a 302 plus
		// gokit's session cookie — already scoped to / where it is set — and
		// the flow cookie scoped to its API path.
		w.Header().Add("Set-Cookie", "session=TOK; Path=/; HttpOnly; Secure; SameSite=Lax")
		w.Header().Add("Set-Cookie", "learn_oidc=FLO; Path=/api/v1/auth/oidc; HttpOnly; Secure; SameSite=Lax; Max-Age=600")
		w.Header().Set("Location", "/login?state=ok")
		w.WriteHeader(http.StatusFound)
	}
	rt.GET("/api/v1/auth/oidc/login", upstream)
	rt.GET("/api/v1/auth/oidc/callback", upstream)
	h := testHandler(t, rt)

	for _, path := range []string{"/auth/sso/login?redirect=%2Fx", "/auth/sso/callback?code=c&state=s"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Cookie", "session=visitor")
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusFound { // the relay answers 302 whatever the API's own code was
			t.Fatalf("%s: status = %d", path, rec.Code)
		}
		if got := rec.Header().Get("Location"); got != "/login?state=ok" {
			t.Errorf("%s: Location = %q", path, got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control = %q", path, got)
		}

		wantQuery := strings.SplitN(path, "?", 2)[1]
		if gotQuery != wantQuery { // request.url's search forwarded verbatim
			t.Errorf("%s: upstream saw query %q", path, gotQuery)
		}
		if gotCookie != "session=visitor" {
			t.Errorf("%s: upstream saw Cookie %q", path, gotCookie)
		}
		if gotXff != "203.0.113.9" {
			t.Errorf("%s: upstream saw XFF %q", path, gotXff)
		}

		want := []string{
			"session=TOK; Path=/; HttpOnly; Secure; SameSite=Lax", // not re-scoped: gokit scopes it at / itself
			"learn_oidc=FLO; Path=/auth/sso; HttpOnly; Secure; SameSite=Lax; Max-Age=600",
		}
		got := rec.Header().Values("Set-Cookie")
		if len(got) != len(want) {
			t.Fatalf("%s: Set-Cookie = %v", path, got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s: Set-Cookie[%d]\n got %q\nwant %q", path, i, got[i], want[i])
			}
		}
	}
}

func TestSsoRelayFailureLandsOnLogin(t *testing.T) {
	rt := httpx.NewRouter()
	rt.GET("/api/v1/auth/oidc/login", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError) // d.fail escaping the handler
	})
	h := testHandler(t, rt)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/auth/sso/login", nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/login?sso_error=sso_unavailable" {
		t.Errorf("Location = %q", got)
	}
	if len(rec.Header().Values("Set-Cookie")) != 0 {
		t.Errorf("a failed sign-in must not set cookies: %v", rec.Header().Values("Set-Cookie"))
	}
}

// --- /avatars/:handle ---------------------------------------------------------

func TestAvatarPinsContentType(t *testing.T) {
	var gotPath, gotINM string
	rt := httpx.NewRouter()
	rt.GET("/api/v1/profiles/:handle/avatar", func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotINM = r.Header.Get("If-None-Match")
		webp := []byte("\x1a\x21\x4c\x63\x00\x00\x00\x00RIFF????WEBPVP8 ")
		w.Header().Set("Content-Type", "image/png") // deliberately wrong: this route pins webp
		w.Header().Set("ETag", `"abc123"`)
		w.Header().Set("Cache-Control", "public, max-age=604800")
		w.WriteHeader(http.StatusOK)
		w.Write(webp)
	})
	h := testHandler(t, rt)

	req := httptest.NewRequest(http.MethodGet, "/avatars/alice_9", nil)
	req.Header.Set("If-None-Match", `"abc123"`) // must reach the API so it can answer 304
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if gotPath != "/api/v1/profiles/alice_9/avatar" {
		t.Errorf("upstream path = %q", gotPath)
	}
	if gotINM != `"abc123"` {
		t.Errorf("If-None-Match not forwarded: %q", gotINM)
	}
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	for k, want := range map[string]string{
		"Content-Type":           "image/webp",
		"X-Content-Type-Options": "nosniff",
		"Content-Disposition":    "inline",
		"ETag":                   `"abc123"`,
		"Cache-Control":          "public, max-age=604800", // forwarded when the API set it
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if !strings.HasPrefix(rec.Body.String(), "\x1a!Lc") {
		t.Errorf("body not passed through: %q", rec.Body.String())
	}
}

func TestAvatarRelays304(t *testing.T) {
	rt := httpx.NewRouter()
	rt.GET("/api/v1/profiles/:handle/avatar", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"abc123"`)
		w.WriteHeader(http.StatusNotModified)
	})
	h := testHandler(t, rt)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/avatars/alice", nil))
	if rec.Code != http.StatusNotModified {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("ETag"); got != `"abc123"` {
		t.Errorf("ETag = %q", got)
	}
}

func TestAvatarRateLimitedHasNoPlaceholderBody(t *testing.T) {
	rt := httpx.NewRouter()
	rt.GET("/api/v1/profiles/:handle/avatar", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		httpx.WriteError(w, httpx.NewFrameworkError(http.StatusTooManyRequests, "Too Many Requests"))
	})
	h := testHandler(t, rt)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/avatars/alice", nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d (429 must not be flattened to 404: the SPA retries it)", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("body = %q, want empty", rec.Body.String())
	}
}

func TestAvatarBadHandleIsBare404(t *testing.T) {
	rt := httpx.NewRouter()
	called := false
	rt.GET("/api/v1/profiles/:handle/avatar", func(w http.ResponseWriter, _ *http.Request) {
		called = true
	})
	h := testHandler(t, rt)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/avatars/NOT-VALID!", nil))
	if rec.Code != http.StatusNotFound || rec.Body.Len() != 0 {
		t.Fatalf("status = %d body = %q, want bare 404", rec.Code, rec.Body.String())
	}
	if called {
		t.Error("the API was consulted for a handle the route itself rejects")
	}
}

// --- /invite/:token -----------------------------------------------------------

func TestInviteClaimSetsCookie(t *testing.T) {
	var gotToken string
	rt := httpx.NewRouter()
	rt.GET("/api/v1/invites/lookup", func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("X-Invite-Token") // a header: the token never rides a query string
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"claimToken": "clm_9Zq"})
	})
	h := testHandler(t, rt)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/invite/TOK-abc", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d", rec.Code)
	}
	// Relative, never an absolute URL built from Host.
	if got := rec.Header().Get("Location"); got != "/invite" {
		t.Errorf("Location = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if gotToken != "TOK-abc" {
		t.Errorf("upstream saw token %q", gotToken)
	}
	want := "learn_invite=clm_9Zq; Max-Age=1800; Path=/invite; HttpOnly; Secure; SameSite=Lax"
	if got := rec.Header().Values("Set-Cookie"); len(got) != 1 || got[0] != want {
		t.Errorf("Set-Cookie = %v, want [%q]", got, want)
	}
}

func TestInviteDeadLinkRedirectsWithoutCookie(t *testing.T) {
	rt := httpx.NewRouter()
	rt.GET("/api/v1/invites/lookup", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteError(w, &httpx.FrameworkError{
			StatusCode: http.StatusGone, Error: "gone", Message: "invite_dead_link", Code: "INVITE_DEAD_LINK",
		})
	})
	h := testHandler(t, rt)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/invite/gone", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/invite" {
		t.Fatalf("status = %d Location = %q", rec.Code, rec.Header().Get("Location"))
	}
	if got := rec.Header().Values("Set-Cookie"); len(got) != 0 {
		t.Errorf("a dead link must not set a claim cookie: %v", got)
	}
}

// --- /invite/claim ---

func TestInviteClaimStaysInItsCookie(t *testing.T) {
	var claim, forwarded string
	var accepted map[string]any
	answer := http.StatusConflict
	rt := httpx.NewRouter()
	rt.GET("/api/v1/invites/lookup", func(w http.ResponseWriter, r *http.Request) {
		claim, forwarded = r.Header.Get("X-Invite-Claim"), r.Header.Get("X-Forwarded-For")
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"email": "new@example.com"})
	})
	rt.POST("/api/v1/invites/accept", func(w http.ResponseWriter, r *http.Request) {
		accepted, _ = httpx.BodyOf(r).Value.(map[string]any)
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "s"})
		httpx.WriteJSON(w, answer, map[string]any{})
	})
	h := testHandler(t, rt)
	send := func(method, path, body string, withClaim bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		if withClaim {
			req.AddCookie(&http.Cookie{Name: "learn_invite", Value: "clm_9Zq"})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := send("GET", "/invite/claim/lookup", "", false); rec.Code != http.StatusBadRequest || claim != "" {
		t.Errorf("without an invitation: %d, asked for %q", rec.Code, claim)
	}
	rec := send("GET", "/invite/claim/lookup", "", true)
	if rec.Code != http.StatusOK || claim != "clm_9Zq" || forwarded != "203.0.113.9" || !strings.Contains(rec.Body.String(), "new@example.com") {
		t.Errorf("lookup: %d, claim %q from %q: %s", rec.Code, claim, forwarded, rec.Body)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("an invitation may be cached")
	}

	// A page cannot choose the claim: what it sends is replaced by the cookie's.
	body := `{"handle":"new","token":"stolen","claimToken":"other"}`
	rec = send("POST", "/invite/claim/accept", body, true)
	if accepted["claimToken"] != "clm_9Zq" || accepted["token"] != nil || accepted["handle"] != "new" {
		t.Errorf("sent on: %v", accepted)
	}
	if cookies := rec.Header().Values("Set-Cookie"); rec.Code != http.StatusConflict || len(cookies) != 1 {
		t.Errorf("a refusal keeps the invitation: %d %v", rec.Code, cookies)
	}
	answer = http.StatusCreated
	rec = send("POST", "/invite/claim/accept", body, true)
	if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 2 || !strings.HasPrefix(cookies[1], "learn_invite=; Max-Age=0") {
		t.Errorf("a used invitation is not cleared: %v", cookies)
	}
	for _, bad := range []string{"", "null", "[1]"} {
		if rec := send("POST", "/invite/claim/accept", bad, true); rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: %d", bad, rec.Code)
		}
	}
}

// --- /settings/account/export ---------------------------------------------------

func TestExportPassthroughKeepsStatusAndDisposition(t *testing.T) {
	rt := httpx.NewRouter()
	rt.GET("/api/v1/me/export", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", `attachment; filename="learn-export.json"`)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"user":1}`))
	})
	h := testHandler(t, rt)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings/account/export", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.Contains(got, "learn-export.json") {
		t.Errorf("Content-Disposition = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q (a new snapshot every time)", got)
	}
	if body := rec.Body.String(); body != `{"user":1}` {
		t.Errorf("body = %q", body)
	}
}

func TestExportForbiddenPassesThrough(t *testing.T) {
	rt := httpx.NewRouter()
	rt.GET("/api/v1/me/export", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteError(w, &httpx.FrameworkError{StatusCode: 403, Error: "Forbidden", Message: "forbidden"})
	})
	h := testHandler(t, rt)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings/account/export", nil))
	if rec.Code != http.StatusForbidden { // 403 is the route's answer for anonymous, not a redirect
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "forbidden") {
		t.Errorf("body = %q", rec.Body.String())
	}
}

// --- POST /admin/imports/stream ---------------------------------------------------

func TestImportStreamProgressive(t *testing.T) {
	release := make(chan struct{})
	rt := httpx.NewRouter()
	rt.POST("/api/v1/admin/imports", func(w http.ResponseWriter, r *http.Request) {
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("upstream Content-Type = %q (the route hard-codes it)", ct)
		}
		// The router's content-type parser has already consumed the wire body,
		// exactly as it does for the real import handler.
		if body := httpx.BodyOf(r); body.Kind != httpx.BodyJSON {
			t.Errorf("upstream body kind = %v", body.Kind)
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		f, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("the stream route needs an http.Flusher through webui")
		}
		fmt.Fprint(w, "{\"type\":\"stage\",\"stage\":\"read\"}\n")
		f.Flush()
		<-release
		fmt.Fprint(w, "{\"type\":\"done\",\"courses\":1}\n")
	})
	srv := httptest.NewServer(testHandler(t, rt))
	defer srv.Close()

	req, err := http.NewRequest(http.MethodPost, srv.URL+"/admin/imports/stream",
		strings.NewReader(`{"zip_b64":"..."}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/octet-stream") // NOT forwarded: replaced by the route's own value
	req.Header.Set("Cookie", "session=admin")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/x-ndjson" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q", got)
	}

	// The first event must arrive while the handler is still blocked on
	// release: buffered delivery would park both lines until the end.
	line := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		sc.Scan()
		line <- sc.Text()
	}()
	select {
	case got := <-line:
		if got != `{"type":"stage","stage":"read"}` {
			t.Errorf("first event = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the first NDJSON event never arrived before the handler finished")
	}
	close(release)
	sc := bufio.NewScanner(resp.Body)
	if !sc.Scan() {
		t.Fatalf("second event missing: %v", sc.Err())
	}
	if got := sc.Text(); got != `{"type":"done","courses":1}` {
		t.Errorf("second event = %q", got)
	}
}
