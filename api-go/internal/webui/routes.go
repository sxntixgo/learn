package webui

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
)

// relaySSO is sso-relay.ts's relaySso: forward the browser navigation's query
// and cookies to the API, answer with its redirect, and re-scope the two
// path-sensitive cookies on the way out. Any failure — here only a dispatch
// error or an upstream that answered something other than a redirect with a
// Location (a 500 from the DB layer) — sends the visitor back to the login
// page rather than to an error page.
func (h *Handler) relaySso(w http.ResponseWriter, r *http.Request, apiPath string) {
	res, err := h.dispatch(r, http.MethodGet, apiPath, r.URL.RawQuery, ssoTimeout, func(hh http.Header) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			hh.Set("X-Forwarded-For", xff) // only when there is one: a degenerate empty value collapses rate-limit keys
		}
	})
	if err == nil && res.status >= 300 && res.status < 400 && res.header.Get("Location") != "" {
		hh := w.Header()
		hh.Set("Location", res.header.Get("Location"))
		hh.Set("Cache-Control", "no-store")
		for _, c := range res.header.Values("Set-Cookie") {
			hh.Add("Set-Cookie", rescopeForWeb(c))
		}
		w.WriteHeader(http.StatusFound)
		return
	}
	redirectSsoUnavailable(w)
}

func redirectSsoUnavailable(w http.ResponseWriter) {
	hh := w.Header()
	hh.Set("Location", "/login?sso_error=sso_unavailable")
	hh.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusFound)
}

// handlePattern is avatars/[handle]/route.ts's HANDLE_PATTERN, re-checked here
// for the same reason it is checked there: a route parameter comes from
// whoever typed the URL.
var handlePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,30}$`)

const avatarCacheControl = "public, max-age=86400"

func (h *Handler) avatar(w http.ResponseWriter, r *http.Request, handle string) {
	if !handlePattern.MatchString(handle) {
		w.WriteHeader(http.StatusNotFound) // the route's bare 404, not an API envelope
		return
	}
	res, err := h.dispatch(r, http.MethodGet, "/api/v1/profiles/"+handle+"/avatar", "", 0, func(hh http.Header) {
		if inm := r.Header.Get("If-None-Match"); inm != "" {
			hh.Set("If-None-Match", inm) // the API answers 304; this route relays it
		}
	})
	if err != nil {
		internalError(w) // an uncaught fetch rejection: Next's answer is a bare 500 too
		return
	}

	hh := w.Header()
	switch {
	case res.status == http.StatusNotModified:
		hh.Set("ETag", res.header.Get("ETag"))
		hh.Set("Cache-Control", headerOr(res.header, "Cache-Control", avatarCacheControl))
		w.WriteHeader(http.StatusNotModified)
	case res.status < 200 || res.status >= 300:
		// No placeholder body and no Retry-After: the caller already has the
		// identicon seed and draws that instead. Only 429 survives verbatim;
		// every other failure — a 500 included — reads as a plain 404 here.
		if res.status == http.StatusTooManyRequests {
			w.WriteHeader(http.StatusTooManyRequests)
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	default:
		// Pinned rather than forwarded: the API only ever stores WebP it
		// encoded itself, and this is the header a browser decides what to do
		// with the bytes from.
		hh.Set("Content-Type", "image/webp")
		hh.Set("X-Content-Type-Options", "nosniff")
		hh.Set("Content-Disposition", "inline")
		hh.Set("ETag", res.header.Get("ETag"))
		hh.Set("Cache-Control", headerOr(res.header, "Cache-Control", avatarCacheControl))
		hh.Set("Content-Length", strconv.Itoa(len(res.body)))
		w.WriteHeader(http.StatusOK) // the route pins 200, whatever 2xx the API said
		_, _ = w.Write(res.body)
	}
}

func (h *Handler) invite(w http.ResponseWriter, r *http.Request, token string) {
	// The token travels in a header, never a query string: it is the
	// credential, and request URLs outlive this response in logs.
	res, err := h.dispatch(r, http.MethodGet, "/api/v1/invites/lookup", "", 0, func(hh http.Header) {
		hh.Set("X-Invite-Token", token)
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			hh.Set("X-Forwarded-For", xff)
		} else if rip := r.Header.Get("X-Real-Ip"); rip != "" {
			hh.Set("X-Forwarded-For", rip) // forwardedHeaders() in the retired Next app
			hh.Set("X-Real-Ip", rip)
		}
	})
	if err != nil {
		internalError(w)
		return
	}

	var claim string
	switch {
	case res.status == http.StatusGone || res.status == http.StatusBadRequest:
		// Unknown, expired, revoked, spent or already opened — all answer the
		// same way and all mean "no cookie"; the /invite page renders the dead
		// state from its absence.
	case res.status >= 200 && res.status < 300:
		var preview struct {
			ClaimToken *string `json:"claimToken"`
		}
		if err := json.Unmarshal(res.body, &preview); err != nil {
			internalError(w) // res.json() rejecting threw the route handler too
			return
		}
		if preview.ClaimToken != nil {
			claim = *preview.ClaimToken
		}
	default:
		internalError(w) // previewInvite threw; Next's unhandled-rejection answer
		return
	}

	hh := w.Header()
	// A RELATIVE Location, never an absolute URL built from the request: an
	// absolute one carries whatever Host the server saw, and behind a proxy or
	// in tests that is not the origin the cookie was just issued to. 303 so
	// the browser GETs /invite; no-store so a cached redirect cannot strand a
	// later visitor on someone else's claim cookie.
	hh.Set("Location", "/invite")
	hh.Set("Cache-Control", "no-store")
	if claim != "" {
		hh.Add("Set-Cookie", inviteClaimCookie(claim))
	}
	w.WriteHeader(http.StatusSeeOther)
}

// inviteClaimCookie mirrors INVITE_CLAIM_COOKIE/OPTIONS as next/server
// serializes them (@edge-runtime/cookies' attribute order: Max-Age, Path,
// HttpOnly, Secure, SameSite): the claim lives 30 minutes and only rides on
// /invite requests.
func inviteClaimCookie(claim string) string {
	return "learn_invite=" + cookieValueSafe.ReplaceAllString(claim, "") +
		"; Max-Age=1800; Path=/invite; HttpOnly; Secure; SameSite=Lax"
}

// cookieValueSafe keeps a claim token that somehow holds a delimiter from
// forging attributes in the Set-Cookie line (';' and ',' are exactly what it
// drops). Claim tokens are base64url and never do; this is containment, not
// encoding — '=' padding must survive.
var cookieValueSafe = regexp.MustCompile(`[^A-Za-z0-9_\-.~+/=]`)

func (h *Handler) accountExport(w http.ResponseWriter, r *http.Request) {
	res, err := h.dispatch(r, http.MethodGet, "/api/v1/me/export", "", 0, nil)
	if err != nil {
		internalError(w)
		return
	}
	hh := w.Header()
	ct := res.header.Get("Content-Type")
	if ct == "" {
		ct = "application/json"
	}
	hh.Set("Content-Type", ct)
	if cd := res.header.Get("Content-Disposition"); cd != "" {
		hh.Set("Content-Disposition", cd)
	}
	hh.Set("Cache-Control", "no-store") // a fresh snapshot every time, 403s included
	hh.Set("Content-Length", strconv.Itoa(len(res.body)))
	w.WriteHeader(res.status) // 403 (anonymous or admin: me:export is SELF-only) passes through untranslated
	_, _ = w.Write(res.body)
}

func (h *Handler) importStream(w http.ResponseWriter, r *http.Request) {
	h.dispatchStream(r, w, func(hh http.Header) {
		ct := hh.Get("Content-Type")
		for k := range hh { // the route forwards nothing else — no ETag, no Set-Cookie
			if k != "Content-Type" {
				delete(hh, k)
			}
		}
		if ct == "" {
			ct = "application/x-ndjson"
		}
		hh.Set("Content-Type", ct)
		hh.Set("Cache-Control", "no-cache") // every call is a real clone and a real database write
	})
}

func headerOr(h http.Header, name, fallback string) string {
	if v := h.Get(name); v != "" {
		return v
	}
	return fallback
}

// internalError is what Next answers when a route handler rejects: the same
// bare text/plain 500 for every one of these routes' unreachable upstreams.
func internalError(w http.ResponseWriter) {
	http.Error(w, "Internal Server Error", http.StatusInternalServerError)
}
