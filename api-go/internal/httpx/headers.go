package httpx

import "net/http"

// SecurityHeaders is the onSend hook of api/src/security-headers.ts: every
// response — handler-produced or framework-generated, 200 or 404 alike —
// carries nosniff, no-referrer and DENY, and nothing but /api/v1/health is
// exempt from the no-store pair. The comparison is against request.url
// (path+query), matching Fastify exactly: a query string puts health back
// under no-store there, so it does here.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		if r.URL.RequestURI() != "/api/v1/health" {
			h.Set("Cache-Control", "no-store, private")
			h.Set("Pragma", "no-cache")
		}
		next.ServeHTTP(w, r)
	})
}
