package webui

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
)

// The invite claim (learn_invite) is an HttpOnly cookie scoped to /invite, set
// by GET /invite/:token (routes.go). Next's /invite page and its accept action
// read it on the server; the SPA cannot (and must not: it is a credential), so
// these two routes live under /invite/ where the browser sends it, and attach
// it to the API call here — the claim never reaches page script.

const inviteClaimCookieName = "learn_invite"

func inviteClaim(r *http.Request) string {
	if c, err := r.Cookie(inviteClaimCookieName); err == nil {
		return c.Value
	}
	return ""
}

// GET /invite/claim/lookup — previewInvite({kind: 'claim'}): the API's
// /invites/lookup answer verbatim. No claim cookie → 400, which the SPA reads
// as "no invitation" exactly like the API's own 400/410.
func (h *Handler) inviteClaimLookup(w http.ResponseWriter, r *http.Request) {
	claim := inviteClaim(r)
	if claim == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": "No invitation in progress."})
		return
	}
	res, err := h.dispatch(r, http.MethodGet, "/api/v1/invites/lookup", "", 0, func(hh http.Header) {
		hh.Set("X-Invite-Claim", claim)
		forwardFor(hh, r)
	})
	if err != nil {
		internalError(w)
		return
	}
	relay(w, res, nil)
}

// POST /invite/claim/accept — the accept action: the form's fields as JSON,
// with token/claimToken taken from the cookie (never from the page). On
// success the spent claim is cleared, as actions.ts did.
func (h *Handler) inviteClaimAccept(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil || body == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": "Invalid request body."})
		return
	}
	body["token"] = nil
	body["claimToken"] = inviteClaim(r)
	payload, _ := json.Marshal(body)
	res, err := h.dispatchBody(r, http.MethodPost, "/api/v1/invites/accept", payload, func(hh http.Header) {
		hh.Set("Content-Type", "application/json")
		forwardFor(hh, r)
	})
	if err != nil {
		internalError(w)
		return
	}
	var extra []string
	if res.status >= 200 && res.status < 300 {
		extra = []string{inviteClaimCookieName + "=; Max-Age=0; Path=/invite; HttpOnly; Secure; SameSite=Lax"}
	}
	relay(w, res, extra)
}

func forwardFor(hh http.Header, r *http.Request) {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		hh.Set("X-Forwarded-For", xff)
	}
}

func relay(w http.ResponseWriter, res *capture, extraCookies []string) {
	hh := w.Header()
	if ct := res.header.Get("Content-Type"); ct != "" {
		hh.Set("Content-Type", ct)
	}
	hh.Set("Cache-Control", "no-store")
	for _, c := range res.header.Values("Set-Cookie") {
		hh.Add("Set-Cookie", c)
	}
	for _, c := range extraCookies {
		hh.Add("Set-Cookie", c)
	}
	w.WriteHeader(res.status)
	_, _ = w.Write(res.body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// dispatchBody is dispatch with a request body.
func (h *Handler) dispatchBody(r *http.Request, method, path string, body []byte, extra func(http.Header)) (*capture, error) {
	req, err := http.NewRequestWithContext(r.Context(), method, "http://learn.invalid"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.RemoteAddr = r.RemoteAddr
	copyCookies(req.Header, r)
	if extra != nil {
		extra(req.Header)
	}
	rec := &captureWriter{}
	h.rt.ServeHTTP(rec, req)
	return &capture{status: rec.status, header: rec.header.Clone(), body: rec.body.Bytes()}, nil
}
