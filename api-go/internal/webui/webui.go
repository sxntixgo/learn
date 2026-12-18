// Package webui serves the built SPA (spa/dist) from learn-api on the same
// origin as /api/v1, replacing the Next.js container
// (docs/plans/2026-12-18-web-spa-plan.md). It is mounted only when
// LEARN_WEB_DIR points at a build directory; without it nothing changes.
//
// Three jobs: static files from the build dir, an index.html fallback for any
// other GET/HEAD (the SPA's client-side routes), and the six server-only web
// routes ported from web/app/**\route.ts — which now dispatch to the API
// router in process instead of relaying HTTP to themselves.
package webui

import (
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sxntixgo/learn/api-go/internal/httpx"
)

// csp is buildCsp() from web/proxy.ts minus the nonce: Vite emits no inline
// script, so 'self' alone carries every chunk (plan: "the CSP of web/proxy.ts
// minus the nonce"). Every other directive is proxy.ts verbatim.
const csp = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; manifest-src 'self'; font-src 'self'; connect-src 'self'; " +
	"form-action 'self'; base-uri 'none'; frame-ancestors 'none'; object-src 'none'"

// Handler answers every non-/api route when a build dir is configured.
type Handler struct {
	dir string        // cleaned at New, so the containment check has a stable form
	rt  *httpx.Router // in-process dispatch target for the six ported routes: the bare router — those Next route handlers rebuilt every response header from scratch, middleware decorations included, so wrapping them would only be wrong twice over
	api http.Handler  // SecurityHeaders(rt) — anything under /api/ keeps exactly the wire behavior it has today
}

func New(dir string, rt *httpx.Router) *Handler {
	return &Handler{dir: filepath.Clean(dir), rt: rt, api: httpx.SecurityHeaders(rt)}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if strings.HasPrefix(p, "/api/") {
		// Unknown /api paths keep Fastify's 404 envelope. The refresh cookie is
		// re-scoped to / so a page load can spend it (refresh.go) — exactly
		// what Next's auth-cookies.ts / proxy.ts did on this same origin.
		h.api.ServeHTTP(&refreshScopeWriter{ResponseWriter: w}, r)
		return
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		switch p {
		case "/auth/sso/login":
			h.relaySso(w, r, "/api/v1/auth/oidc/login")
			return
		case "/auth/sso/callback":
			h.relaySso(w, r, "/api/v1/auth/oidc/callback")
			return
		case "/settings/account/export":
			h.accountExport(w, r)
			return
		case "/invite/claim/lookup":
			h.inviteClaimLookup(w, r)
			return
		}
		if handle, ok := singleSegment(p, "/avatars/"); ok {
			h.avatar(w, r, handle)
			return
		}
		if token, ok := singleSegment(p, "/invite/"); ok {
			h.invite(w, r, token)
			return
		}
		h.serveStaticOrFallback(w, r)
		return
	case http.MethodPost:
		if p == "/admin/imports/stream" {
			h.importStream(w, r)
			return
		}
		if p == "/invite/claim/accept" {
			h.inviteClaimAccept(w, r)
			return
		}
	}

	// Everything else — POST to a page path, PUT /whatever — keeps the API's
	// Fastify-style 404 envelope, exactly as without webui mounted.
	h.api.ServeHTTP(w, r)
}

// singleSegment matches exactly one non-empty segment after prefix: "/invite/ab"
// yes, "/invite/" and "/invite/a/b" no — mirroring Next's [token] dynamic route.
func singleSegment(p, prefix string) (string, bool) {
	if !strings.HasPrefix(p, prefix) {
		return "", false
	}
	v := p[len(prefix):]
	if v == "" || strings.Contains(v, "/") {
		return "", false
	}
	return v, true
}

// serveStaticOrFallback serves a real file from the build dir; anything else
// (unknown path, directory request — never a listing) falls back to
// index.html as the SPA document: no-store plus proxy.ts's security headers.
func (h *Handler) serveStaticOrFallback(w http.ResponseWriter, r *http.Request) {
	// path.Clean on a rooted path resolves every ".." without leaving the
	// root, so the joined path cannot escape dir; the prefix check below is
	// belt-and-braces, not load-bearing.
	p := path.Clean("/" + r.URL.Path)
	if p != "/" {
		full := filepath.Join(h.dir, filepath.FromSlash(p))
		if !strings.HasPrefix(full, h.dir+string(filepath.Separator)) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if fi, err := os.Stat(full); err == nil && fi.Mode().IsRegular() {
			if f, err := os.Open(full); err == nil {
				defer f.Close()
				h.serveFile(w, r, p, f, fi)
				return
			}
		}
	}

	index := filepath.Join(h.dir, "index.html")
	data, err := os.ReadFile(index)
	if err != nil {
		// A build dir without index.html is a misconfiguration: answer the
		// same 404 envelope an unset LEARN_WEB_DIR would.
		h.api.ServeHTTP(w, r)
		return
	}
	if shouldRefresh(r) {
		h.refreshSession(w, r)
	}
	setHTMLHeaders(w.Header(), r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

// serveFile is a build asset or root file. /assets/* (Vite's hashed, content-
// addressed output) caches for a year; everything else revalidates every time.
func (h *Handler) serveFile(w http.ResponseWriter, r *http.Request, p string, f *os.File, fi os.FileInfo) {
	w.Header().Set("Content-Type", contentType(p))
	if strings.HasPrefix(p, "/assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, p, fi.ModTime(), f) // HEAD, Range and Content-Length for free
}

// setHTMLHeaders is proxy.ts's response headers for an HTML document: CSP (no
// nonce), nosniff, its own referrer policy overriding the API-wide one, DENY,
// permissions — plus no-store and HSTS only over real TLS.
func setHTMLHeaders(h http.Header, r *http.Request) {
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), interest-cohort=()")
	if isSecureRequest(r) {
		h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
	}
	h.Set("Cache-Control", "no-store")
}

// isSecureRequest mirrors proxy.ts: behind Caddy the hop to here is plain
// HTTP, so trust the forwarded proto's first value.
func isSecureRequest(r *http.Request) bool {
	forwarded := r.Header.Get("X-Forwarded-Proto")
	if forwarded == "" {
		return r.TLS != nil
	}
	return strings.TrimSpace(strings.Split(forwarded, ",")[0]) == "https"
}

// contentTypes covers what a Vite build emits; mime.TypeByExtension leans on
// the host's /etc/mime.types, which is not something a container image should
// vary its wire behavior over.
var contentTypes = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".json":        "application/json; charset=utf-8",
	".webmanifest": "application/manifest+json",
	".svg":         "image/svg+xml",
	".png":         "image/png",
	".jpg":         "image/jpeg",
	".jpeg":        "image/jpeg",
	".gif":         "image/gif",
	".webp":        "image/webp",
	".ico":         "image/vnd.microsoft.icon",
	".woff2":       "font/woff2",
	".woff":        "font/woff",
	".ttf":         "font/ttf",
	".txt":         "text/plain; charset=utf-8",
}

func contentType(p string) string {
	ext := strings.ToLower(path.Ext(p))
	if ct, ok := contentTypes[ext]; ok {
		return ct
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return "application/octet-stream"
}
