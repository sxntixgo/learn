package webui

import (
	"bytes"
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// ssoTimeout is sso-relay.ts's AbortSignal.timeout(25_000): sign-in can chain
// two provider calls of up to 10s each inside the API, so the relay waits for
// both. The other ported routes fetched without a timeout and get none here —
// the server's own deadlines bound them.
const ssoTimeout = 25 * time.Second

// capture is what a buffered dispatch keeps of the upstream response: the
// same fields web/app/**/route.ts read off the fetch() Response it used to
// make (status, a few headers, the body).
type capture struct {
	status int
	header http.Header
	body   []byte
}

// captureWriter buffers one in-process router response. It deliberately does
// NOT implement http.Flusher: a route that flushes progress events must go
// through dispatchStream instead of silently losing its streaming here.
type captureWriter struct {
	status      int
	header      http.Header
	body        bytes.Buffer
	wroteHeader bool
}

func (c *captureWriter) Header() http.Header {
	if c.header == nil {
		c.header = make(http.Header)
	}
	return c.header
}

func (c *captureWriter) WriteHeader(code int) {
	if !c.wroteHeader {
		c.status = code
		c.wroteHeader = true
	}
}

func (c *captureWriter) Write(p []byte) (int, error) {
	if !c.wroteHeader {
		c.WriteHeader(http.StatusOK) // net/http's implied status
	}
	return c.body.Write(p)
}

// dispatch runs a rewritten request through the router in process and buffers
// the response — the port of `await fetch(...)` plus reading res.json()/
// arrayBuffer(). Cookies ride along: this API authenticates from the learn_at
// cookie itself (api-go/internal/auth/actor.go), so forwarding the visitor's
// Cookie header is exactly what web/app/** did with `{ cookie }`.
func (h *Handler) dispatch(
	r *http.Request, method, path, rawQuery string, timeout time.Duration,
	extra func(http.Header),
) (*capture, error) {
	ctx := r.Context()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	target := "http://learn.invalid" + path
	if rawQuery != "" {
		target += "?" + rawQuery // relaySso forwards request.url's search verbatim
	}
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, err
	}
	req.RemoteAddr = r.RemoteAddr // the API rate-limits per IP; keep the socket peer
	copyCookies(req.Header, r)
	if extra != nil {
		extra(req.Header)
	}

	rec := &captureWriter{}
	h.rt.ServeHTTP(rec, req)
	return &capture{status: rec.status, header: rec.header.Clone(), body: rec.body.Bytes()}, nil
}

// passthroughWriter is the streaming dispatch's ResponseWriter — the port of
// `new Response(upstream.body, { status, headers })`: upstream bytes reach the
// client as the API writes them (NDJSON events one by one), while fix rewrites
// the header map to exactly what the Next route constructed before anything
// goes on the wire. The status passes through untouched: WriteHeader forwards
// it, an implied 200 is net/http's own.
type passthroughWriter struct {
	w     http.ResponseWriter
	fix   func(http.Header)
	begun bool
}

func (p *passthroughWriter) Header() http.Header { return p.w.Header() }

func (p *passthroughWriter) WriteHeader(code int) {
	p.begin()
	p.w.WriteHeader(code)
}

func (p *passthroughWriter) Write(b []byte) (int, error) {
	p.begin() // headers must be final before the first byte flushes
	return p.w.Write(b)
}

// Flush forwards flushing so progressive delivery survives: without it a
// streaming handler's w.(http.Flusher) assertion would fail and its events
// would sit in the buffer until the import finished — the exact behavior this
// route exists to avoid.
func (p *passthroughWriter) Flush() {
	if f, ok := p.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (p *passthroughWriter) begin() {
	if p.begun {
		return
	}
	p.begun = true
	p.fix(p.w.Header())
}

// dispatchStream POSTs the request body verbatim to /api/v1/admin/imports and
// pipes the response through, headers fixed on first write. r.Body goes to the
// router unread: an oversized upload is refused by the API's own 1 MiB reader
// with Fastify's 413 envelope, exactly as a direct POST would be.
func (h *Handler) dispatchStream(r *http.Request, w http.ResponseWriter, fix func(http.Header)) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		"http://learn.invalid/api/v1/admin/imports", r.Body)
	if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError) // fetch() throwing took Next's route down the same way
		return
	}
	req.ContentLength = r.ContentLength
	req.RemoteAddr = r.RemoteAddr
	req.Header.Set("Content-Type", "application/json") // the route hard-codes it; the browser's value is not forwarded
	copyCookies(req.Header, r)
	h.rt.ServeHTTP(&passthroughWriter{w: w, fix: fix}, req)
}

func copyCookies(dst http.Header, src *http.Request) {
	for _, c := range src.Header.Values("Cookie") {
		dst.Add("Cookie", c)
	}
}

// rescopeForWeb is sso-relay.ts's rescopeForWeb: the refresh cookie moves to
// `/` (the API scopes it to /api/v1/auth, a path this origin serves nothing
// under), and the sign-in flow cookie from the API's scope to /auth/sso, where
// the browser will bring it back to the callback. Any other cookie — notably
// learn_at — passes through verbatim.
func rescopeForWeb(header string) string {
	switch {
	case strings.HasPrefix(header, refreshCookie+"="):
		return withPath(header, "/")
	case strings.HasPrefix(header, flowCookie+"="):
		return withPath(header, ssoWebPath)
	default:
		return header
	}
}

const (
	refreshCookie = "learn_rt"
	flowCookie    = "learn_oidc"
	ssoWebPath    = "/auth/sso"
)

// pathAttr is the relay's /;\s*Path=[^;]*/i. JS replace() with a non-global
// regex swaps only the first match, hence the manual splice below.
var pathAttr = regexp.MustCompile(`(?i);\s*Path=[^;]*`)

func withPath(header, p string) string {
	if loc := pathAttr.FindStringIndex(header); loc != nil {
		return header[:loc[0]] + "; Path=" + p + header[loc[1]:]
	}
	return header + "; Path=" + p
}
