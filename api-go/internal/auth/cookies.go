package auth

import (
	"fmt"
	"net/http"
	"time"
)

// Session cookies, attribute-for-attribute like @fastify/cookie serializes
// them (name=value; Max-Age; Domain; Path; Expires; HttpOnly; Secure;
// SameSite — that package's exact order). httpOnly+Secure keeps the tokens
// out of JavaScript's reach; the refresh cookie is scoped to /api/v1/auth
// because it is a credential only those routes can spend.
const (
	AccessCookie       = "learn_at"
	RefreshCookie      = "learn_rt"
	RefreshCookiePath  = "/api/v1/auth"
	refreshTTLDays     = 30
	refreshTTLSeconds  = refreshTTLDays * 24 * 60 * 60
	accessMaxAgeSecond = AccessTokenTTLSeconds
)

// SetSessionCookies mirrors setSessionCookies: the access cookie carries the
// fixed TTL; the refresh cookie's Max-Age is derived from the row's own
// expiry so a rotated family never outlives it.
func SetSessionCookies(w http.ResponseWriter, accessToken, refreshToken string, refreshExpiresAt time.Time, now time.Time) {
	maxAge := int64(refreshExpiresAt.Sub(now).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	if maxAge > refreshTTLSeconds {
		maxAge = refreshTTLSeconds
	}

	h := w.Header()
	h.Add("Set-Cookie", fmt.Sprintf("%s=%s; Max-Age=%d; Path=/; HttpOnly; Secure; SameSite=Lax",
		AccessCookie, accessToken, accessMaxAgeSecond))
	h.Add("Set-Cookie", fmt.Sprintf("%s=%s; Max-Age=%d; Path=%s; HttpOnly; Secure; SameSite=Lax",
		RefreshCookie, refreshToken, maxAge, RefreshCookiePath))
}

// ClearSessionCookies mirrors clearSessionCookies: empty value, Max-Age=0 and
// an epoch Expires — all three, because a client that honors only one of them
// still drops the cookie. The paths must match the set attributes exactly or
// the browser keeps a copy under the path that was actually written.
func ClearSessionCookies(w http.ResponseWriter) {
	h := w.Header()
	h.Add("Set-Cookie", clearedCookie(AccessCookie, "/"))
	h.Add("Set-Cookie", clearedCookie(RefreshCookie, RefreshCookiePath))
}

// FlowCookieSet/Clear are the OIDC state cookie: same hardening flags, scoped
// to /api/v1/auth/oidc so only those two routes ever send it.
func FlowCookieSet(w http.ResponseWriter, value string) {
	w.Header().Add("Set-Cookie", fmt.Sprintf(
		"%s=%s; Max-Age=%d; Path=%s; HttpOnly; Secure; SameSite=Lax",
		flowCookieName, value, flowTTLSeconds, flowCookiePath))
}

func FlowCookieClear(w http.ResponseWriter) {
	w.Header().Add("Set-Cookie", clearedCookie(flowCookieName, flowCookiePath))
}

// @fastify/cookie's clearCookie is setCookie with an empty value and opts
// overridden by expires (epoch) plus maxAge 0 — and the package serializes
// Expires via toUTCString(), which for the epoch is that exact literal.
const clearedExpires = "Thu, 01 Jan 1970 00:00:00 GMT"

func clearedCookie(name, path string) string {
	return fmt.Sprintf("%s=; Max-Age=0; Path=%s; Expires=%s; HttpOnly; Secure; SameSite=Lax",
		name, path, clearedExpires)
}
