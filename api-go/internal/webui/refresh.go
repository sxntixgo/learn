package webui

import (
	"net/http"
	"strings"
	"time"
)

// Session refresh on a page load — the port of web/proxy.ts's SESSION REFRESH
// block (read it for the hazard). The access cookie's maxAge is its TTL, so
// "no learn_at but learn_rt present" on a top-level same-origin navigation is
// "expired, renewable": spend the refresh token once, here, before the SPA
// boots, so its first API calls already carry a fresh access token. The API
// answers 403 (not 401) to a caller without a valid token, so the SPA cannot
// tell "expired" from "forbidden" on its own; this is where it is decided.
// Same origin as the API, so the Set-Cookie headers pass through unchanged
// (learn_rt is already re-scoped to / by refreshScopeWriter below).

const accessCookie = "learn_at" // refreshCookie: dispatch.go

func shouldRefresh(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	if _, err := r.Cookie(accessCookie); err == nil {
		return false
	}
	if _, err := r.Cookie(refreshCookie); err != nil {
		return false
	}
	return isDocumentNavigation(r)
}

// isDocumentNavigation: a real page load, never a cross-site arrival (a
// third-party page could otherwise force rotations and, two at once, get the
// family revoked) and never without Sec-Fetch-Site (older browsers: one
// sign-in is cheaper than a session somebody else can destroy).
func isDocumentNavigation(r *http.Request) bool {
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		return false
	}
	if r.Header.Get("Sec-Fetch-Dest") == "iframe" {
		return false
	}
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "same-origin" || site == "none"
}

// refreshSession spends the refresh token in process and relays the API's
// Set-Cookie headers. A declined refresh has already cleared both cookies
// (the API does that), and the SPA then renders signed out — correct for an
// expired or revoked session. A failure to run it must not take the page down.
func (h *Handler) refreshSession(w http.ResponseWriter, r *http.Request) {
	forwardedFor := r.Header.Get("X-Forwarded-For")
	c, err := h.dispatch(r, http.MethodPost, "/api/v1/auth/refresh", "", 5*time.Second, func(hdr http.Header) {
		if forwardedFor != "" { // never an empty one: see proxy.ts
			hdr.Set("X-Forwarded-For", forwardedFor)
		}
	})
	if err != nil {
		return
	}
	for _, v := range c.header.Values("Set-Cookie") {
		w.Header().Add("Set-Cookie", v)
	}
}

// refreshScopeWriter rewrites learn_rt's Path to / on API responses (login,
// refresh, logout's clearing header alike, so a clear still matches the
// cookie it clears). The API itself keeps Path=/api/v1/auth; this happens only
// when the SPA is served (LEARN_WEB_DIR), as the Next hop did before. Flush
// passes through for the NDJSON import stream.
type refreshScopeWriter struct {
	http.ResponseWriter
	done bool
}

func (w *refreshScopeWriter) fix() {
	if w.done {
		return
	}
	w.done = true
	h := w.ResponseWriter.Header()
	vals := h.Values("Set-Cookie")
	if len(vals) == 0 {
		return
	}
	h.Del("Set-Cookie")
	for _, v := range vals {
		if strings.HasPrefix(v, refreshCookie+"=") {
			v = withPath(v, "/")
		}
		h.Add("Set-Cookie", v)
	}
}

func (w *refreshScopeWriter) WriteHeader(code int) {
	w.fix()
	w.ResponseWriter.WriteHeader(code)
}

func (w *refreshScopeWriter) Write(b []byte) (int, error) {
	w.fix()
	return w.ResponseWriter.Write(b)
}

func (w *refreshScopeWriter) Flush() {
	w.fix()
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
