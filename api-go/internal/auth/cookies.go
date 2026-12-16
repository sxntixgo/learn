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
