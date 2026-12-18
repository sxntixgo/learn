package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sxntixgo/learn/api-go/internal/httpx"
)

// testBuild is a stand-in for spa/dist: an index.html and one hashed asset.
func testBuild(t *testing.T) (root, build string) {
	t.Helper()
	root = t.TempDir()
	build = filepath.Join(root, "dist")
	if err := os.MkdirAll(filepath.Join(build, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(rel, body string) {
		if err := os.WriteFile(filepath.Join(build, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("index.html", "<!doctype html><title>learn</title>")
	write("assets/x.js", "console.log(1)\n")
	write("site.webmanifest", `{"name":"learn"}`)
	if err := os.WriteFile(filepath.Join(root, "secret.txt"), []byte("do not read"), 0o644); err != nil {
		t.Fatal(err) // lives OUTSIDE the served root; traversal tests reach for it
	}
	return root, build
}

func TestStaticAssetImmutable(t *testing.T) {
	_, build := testBuild(t)
	h := New(build, httpx.NewRouter())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/x.js", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q", got)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") && !strings.HasPrefix(ct, "application/javascript") {
		t.Errorf("Content-Type = %q", ct)
	}
	if body := rec.Body.String(); body != "console.log(1)\n" {
		t.Errorf("body = %q", body)
	}

	// HEAD is served too (the router's GET auto-HEAD rule, and a build probe).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/assets/x.js", nil))
	if rec.Code != 200 {
		t.Errorf("HEAD status = %d", rec.Code)
	}
}

func TestStaticOtherFileNoCache(t *testing.T) {
	_, build := testBuild(t)
	h := New(build, httpx.NewRouter())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/site.webmanifest", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q", got)
	}
	// The manifest extension is exactly the one http.Server's mime table misses.
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/manifest+json") {
		t.Errorf("Content-Type = %q", ct)
	}
}

func TestFallbackServesIndex(t *testing.T) {
	_, build := testBuild(t)
	h := New(build, httpx.NewRouter())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/courses/42/quiz", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "<title>learn</title>") {
		t.Errorf("body = %q", body)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q (the SPA shell must never be cached)", got)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q", ct)
	}
	// proxy.ts's static headers ride on the HTML.
	for k, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"Referrer-Policy":        "strict-origin-when-cross-origin", // proxy.ts, not no-referrer
		"X-Frame-Options":        "DENY",
		"Permissions-Policy":     "camera=(), microphone=(), geolocation=(), payment=(), usb=(), interest-cohort=()",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}

	// HEAD on a client route works too: the SPA is one URL space.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/courses/42/quiz", nil))
	if rec.Code != 200 {
		t.Errorf("HEAD status = %d", rec.Code)
	}
}

func TestFallbackCspHasNoNonce(t *testing.T) {
	_, build := testBuild(t)
	h := New(build, httpx.NewRouter())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/anything", nil))
	csp := rec.Header().Get("Content-Security-Policy")
	// The nonce is the whole point of the port: no per-request secret exists.
	// 'unsafe-inline' in style-src stays (Shiki's style attributes) — it is
	// script-src that must not carry it.
	if strings.Contains(csp, "nonce-") || strings.Contains(csp, "strict-dynamic") {
		t.Fatalf("CSP still carries nonce machinery: %q", csp)
	}
	for _, directive := range []string{
		"default-src 'none'",
		"script-src 'self';",
		"style-src 'self' 'unsafe-inline'", // the one relaxation, kept verbatim from proxy.ts
		"img-src 'self' data: blob:",
		"manifest-src 'self'",
		"font-src 'self'",
		"connect-src 'self'",
		"object-src 'none'",
		"frame-ancestors 'none'",
		"base-uri 'none'",
		"form-action 'self'",
	} {
		if !strings.Contains(csp, directive) {
			t.Errorf("CSP missing %q: %s", directive, csp)
		}
	}

	// HSTS only over real TLS — proxy.ts's isSecureRequest, via the proxy.
	req := httptest.NewRequest(http.MethodGet, "/anything", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	tlsRec := httptest.NewRecorder()
	h.ServeHTTP(tlsRec, req)
	if got := tlsRec.Header().Get("Strict-Transport-Security"); got != "max-age=63072000; includeSubDomains" {
		t.Errorf("HSTS over https = %q", got)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/anything", nil)) // plain HTTP: no pinning
	if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
		t.Errorf("HSTS on plain HTTP = %q, want absent", got)
	}
}

func TestTraversalRefused(t *testing.T) {
	root, build := testBuild(t)
	h := New(build, httpx.NewRouter())

	for _, path := range []string{"/../secret.txt", "/%2e%2e/secret.txt", "/assets/../../secret.txt"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		// 404 is the fallback's answer for a missing file too; what must never
		// happen is the secret's bytes. (The fallback would serve index.html —
		// either way the assertion below is the one that matters.)
		if strings.Contains(rec.Body.String(), "do not read") {
			t.Errorf("%s leaked %q", path, rec.Body.String())
		}
	}
	if _, err := os.Stat(filepath.Join(root, "secret.txt")); err != nil {
		t.Fatalf("fixture gone: %v", err)
	}
}

func TestUnknownPathOutsideApiKeepsFastify404(t *testing.T) {
	_, build := testBuild(t)
	h := New(build, httpx.NewRouter())

	// A non-GET outside /api/ is still an unknown route: Fastify's envelope,
	// not the SPA fallback and not a bare 405. (The SPA only ever issues GET.)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/auth/sso/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
	var env map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("body = %q: %v", rec.Body.String(), err)
	}
	if env["statusCode"] != float64(404) || env["message"] != "Route POST:/auth/sso/nope not found" {
		t.Errorf("envelope = %v", env)
	}

	// Same for an unregistered /api path, headers included: the whole /api/
	// subtree is exactly today's wire behavior.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store, private" {
		t.Errorf("Cache-Control on an API response = %q", got)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("DELETE /api status = %d", rec.Code)
	}
}

func TestApiRoutesStillServed(t *testing.T) {
	_, build := testBuild(t)
	rt := httpx.NewRouter()
	rt.GET("/api/v1/ping", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"pong": "yes"})
	})
	h := New(build, rt)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "pong") {
		t.Fatalf("status = %d body = %q", rec.Code, rec.Body.String())
	}
	// The no-store pair SecurityHeaders adds for everything but health.
	if got := rec.Header().Get("Cache-Control"); got != "no-store, private" {
		t.Errorf("Cache-Control = %q", got)
	}

	// ...and health keeps its exemption through webui too.
	rt.GET("/api/v1/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(204)
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if got := rec.Header().Get("Cache-Control"); got != "" {
		t.Errorf("health Cache-Control = %q, want exempt", got)
	}
}

func TestDirectoryNeverListed(t *testing.T) {
	_, build := testBuild(t)
	h := New(build, httpx.NewRouter())

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/", nil))
	if strings.Contains(rec.Body.String(), "x.js") { // the fallback's index.html is fine; a listing is not
		t.Errorf("directory listing served: %q", rec.Body.String())
	}
}
