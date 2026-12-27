package auth

// /api/v1/feedback: the Feedback button. GET says whether it shows; POST sends what a signed-in
// person wrote, with up to three screenshots, through gokit's feedback.Handler to the todo app,
// where it becomes a task in the key owner's Feedback list. The key never reaches the browser. The
// Lax session cookie keeps cross-site POSTs out, as for every other write.
//
// /api/v1/admin/feedback (instance:settings): the address, the key and an On/Off switch, kept in
// feedback_settings with the key sealed by APP_SECRET. FEEDBACK_URL and FEEDBACK_KEY are only the
// start. Off is enforced here, not only by hiding the button.

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/sxntixgo/gokit/audit"
	"github.com/sxntixgo/gokit/feedback"
	"github.com/sxntixgo/gokit/session"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

const (
	feedbackPath         = "/api/v1/feedback"
	feedbackSettingsPath = "/api/v1/admin/feedback"
	noFeedbackStore      = "Saving feedback settings in the app needs APP_SECRET. Until then, feedback comes from FEEDBACK_URL and FEEDBACK_KEY."
)

// FeedbackOptions are the environment's start (URL, Key) and where Settings, Feedback is kept:
// Store is nil without APP_SECRET, and then only the environment counts.
type FeedbackOptions struct {
	URL, Key string
	List     string // FEEDBACK_LIST: the todo list it lands in, empty for Feedback
	Store    feedback.Store
	Audit    audit.Sink
}

// feedbackSettingsView is feedback.View (never the key) plus whether it can be saved here.
type feedbackSettingsView struct {
	feedback.View
	Available         bool   `json:"available"`
	UnavailableReason string `json:"unavailable_reason"`
}

// RegisterFeedback mounts the Feedback button (GET and POST) and Settings, Feedback (GET and PUT).
func RegisterFeedback(rt *httpx.Router, pool *db.Pool, o FeedbackOptions) {
	cfg := feedback.Config{
		URL: strings.TrimSpace(o.URL), Key: strings.TrimSpace(o.Key), List: strings.TrimSpace(o.List), App: "learn",
		Who: func(r *http.Request) (string, bool) { return feedbackSender(r, pool) },
	}
	var mgr *feedback.Manager
	unavailable := noFeedbackStore
	if o.Store != nil {
		var err error
		mgr, err = feedback.NewManager(context.Background(), feedback.ManagerConfig{
			Store: o.Store, Env: feedback.Settings{URL: o.URL, Key: o.Key, List: o.List}, Audit: o.Audit,
		})
		if err != nil {
			log.Printf("feedback settings could not be loaded; feedback is off: %v", err)
			unavailable = "The saved feedback settings could not be read (is the database migrated?). Check the server log."
			cfg.URL, cfg.Key = "", "" // not the environment over what an admin may have switched off
		} else {
			cfg.Settings = mgr.Current
		}
	}
	h := feedback.Handler(cfg)
	rt.GET(feedbackPath, h.ServeHTTP)
	rt.POSTOwnBody(feedbackPath, h.ServeHTTP) // multipart, capped by feedback.Handler

	view := func() feedbackSettingsView {
		if mgr == nil {
			return feedbackSettingsView{View: feedback.View{Source: feedback.SourceOff}, UnavailableReason: unavailable}
		}
		return feedbackSettingsView{View: mgr.View(), Available: true}
	}
	guard := func(w http.ResponseWriter, r *http.Request, action string) (policy.Actor, bool) {
		actor := ResolveActor(r, pool)
		if !policy.Can(actor, action, policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return policy.Actor{}, false
		}
		return actor, true
	}
	rt.GET(feedbackSettingsPath, func(w http.ResponseWriter, r *http.Request) {
		if _, ok := guard(w, r, "instance:settings:read"); ok {
			httpx.WriteJSON(w, http.StatusOK, view())
		}
	})
	rt.PUT(feedbackSettingsPath, func(w http.ResponseWriter, r *http.Request) {
		actor, ok := guard(w, r, "instance:settings:update")
		if !ok {
			return
		}
		if mgr == nil {
			httpx.WriteMessage(w, http.StatusConflict, unavailable)
			return
		}
		var patch feedback.Patch
		raw, err := json.Marshal(httpx.BodyOf(r).Value) // the middleware already parsed (and capped) the body
		if err == nil {
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.DisallowUnknownFields()
			err = dec.Decode(&patch)
		}
		if err != nil {
			httpx.WriteMessage(w, http.StatusBadRequest, "Send the settings as a JSON object.")
			return
		}
		_, err = mgr.Update(r.Context(), actor.ID, patch)
		var bad *feedback.ValidationError
		switch {
		case err == nil:
			httpx.WriteJSON(w, http.StatusOK, view())
		case errors.As(err, &bad):
			httpx.WriteMessage(w, http.StatusBadRequest, bad.Msg)
		default:
			log.Printf("feedback settings save failed: %v", err)
			httpx.WriteMessage(w, http.StatusInternalServerError, "The feedback settings could not be saved.")
		}
	})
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
