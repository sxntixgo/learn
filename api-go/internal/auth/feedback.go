package auth

// /api/v1/feedback: the Feedback button. GET says whether it shows (FEEDBACK_URL and
// FEEDBACK_KEY set); POST sends what a signed-in person wrote, with up to three
// screenshots, through gokit's feedback.Handler to the todo app, where it becomes a
// task in the key owner's Feedback list. The key never reaches the browser. The Lax
// session cookie keeps cross-site POSTs out, as for every other write.

import (
	"net/http"
	"strings"

	"github.com/sxntixgo/gokit/feedback"
	"github.com/sxntixgo/gokit/session"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
)

const feedbackPath = "/api/v1/feedback"

// RegisterFeedback mounts the Feedback button's one route, GET and POST.
func RegisterFeedback(rt *httpx.Router, pool *db.Pool, url, key string) {
	h := feedback.Handler(feedback.Config{
		URL: strings.TrimSpace(url), Key: strings.TrimSpace(key), App: "learn",
		Who: func(r *http.Request) (string, bool) { return feedbackSender(r, pool) },
	})
	rt.GET(feedbackPath, h.ServeHTTP)
	rt.POSTOwnBody(feedbackPath, h.ServeHTTP) // multipart, capped by feedback.Handler
}

// feedbackSender names the active account of this session: "Name <email>", or the e-mail.
func feedbackSender(r *http.Request, pool *db.Pool) (string, bool) {
	s, ok := session.FromContext(r.Context())
	if !ok || s.UserID == "" {
		return "", false
	}
	var name, email string
	if err := pool.QueryRow(r.Context(), `select coalesce(display_name, ''), email from users where id = $1 and status = 'active'`,
		s.UserID).Scan(&name, &email); err != nil {
		return "", false
	}
	return senderName(name, email), true
}

func senderName(name, email string) string {
	if name = strings.TrimSpace(name); name != "" {
		return name + " <" + email + ">"
	}
	return email
}
