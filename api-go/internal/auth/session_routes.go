package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/gokit/session"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/password"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// The session-lifecycle routes of internal/auth: logout, logout-all and
// password. There is no refresh route any more — a gokit session slides its
// own expiry on use (Manager.Load), so the SPA has nothing to renew and reads
// a 401/403 as signed out. Register (login.go) wires them all.

const expiredSession = "Your session has expired. Please sign in again."

func registerSessionRoutes(rt *httpx.Router, d *loginDeps) {
	rt.POST("/api/v1/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		// Keyed off the cookie rather than the actor: signing out must work
		// for a session that Middleware already decided is dead. End deletes
		// what it can and clears the cookie either way — logout is idempotent,
		// junk tokens included.
		if err := d.sessions.End(r.Context(), w, r); err != nil {
			d.fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	rt.POST("/api/v1/auth/logout-all", func(w http.ResponseWriter, r *http.Request) {
		actor := ResolveActor(r, d.pool)

		// Through the policy seam like every other route: an anonymous actor
		// is refused by can(), not by a check written here.
		if !policy.Can(actor, "session:revoke:all", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		sessionsLeft, err := d.sessions.EndUser(r.Context(), actor.ID)
		if err != nil {
			d.fail(w, err)
			return
		}
		meta, _ := json.Marshal(map[string]int{"sessions": sessionsLeft})
		if _, err := d.pool.Exec(r.Context(),
			`insert into audit_log (actor_id, action, target, meta)
         values ($1, 'auth.logout_all', null, $2::jsonb)`,
			actor.ID, string(meta)); err != nil {
			d.fail(w, err)
			return
		}

		// EndUser deleted every row including this request's; End exists here
		// only for its other half — dropping the cookie. The delete finds no
		// row and its ErrNotFound is that expected silence, not a failure:
		// the browser is being signed out regardless.
		_ = d.sessions.End(r.Context(), w, r)
		w.WriteHeader(http.StatusNoContent)
	})

	rt.POST("/api/v1/auth/password", func(w http.ResponseWriter, r *http.Request) {
		actor := ResolveActor(r, d.pool)
		if !policy.Can(actor, "me:password:update", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		body := bodyFields(httpx.BodyOf(r))
		currentPassword, _ := body["currentPassword"].(string)
		newPassword, _ := body["newPassword"].(string)

		// Shape first, before the expensive verify and before anything is
		// read — same order as every other route here. .length counts UTF-16
		// units in JS, so it does here.
		if httpx.UTF16Len(newPassword) < password.MinPasswordLength {
			httpx.WriteMessage(w, http.StatusBadRequest,
				"newPassword must be at least "+strconv.Itoa(password.MinPasswordLength)+" characters.")
			return
		}
		if httpx.UTF16Len(newPassword) > password.MaxPasswordLength {
			httpx.WriteMessage(w, http.StatusBadRequest,
				"newPassword must be at most "+strconv.Itoa(password.MaxPasswordLength)+" characters.")
			return
		}
		if newPassword == currentPassword {
			httpx.WriteMessage(w, http.StatusBadRequest, "The new password must be different from the current one.")
			return
		}

		// A password-guessing oracle otherwise: unlimited attempts at
		// currentPassword inside a stolen session. Same limiter as login,
		// re-keyed so a lockout here does not freeze logins and vice versa.
		throttleKeys := []string{"pw-ip:" + clientIP(r), "pw-account:" + actor.ID}
		decision := d.rateLimiter.Check(throttleKeys)
		if !decision.Allowed {
			w.Header().Set("Retry-After", strconv.Itoa(decision.RetryAfterSeconds))
			httpx.WriteMessage(w, http.StatusTooManyRequests, "Too many attempts. Try again later.")
			return
		}

		stored, err := findPasswordHash(r.Context(), d.pool, actor.ID)
		if err != nil {
			d.fail(w, err)
			return
		}
		ok := false
		if stored != nil {
			ok, _ = password.Verify(currentPassword, *stored)
		}
		if !ok {
			d.rateLimiter.RecordFailure(throttleKeys)
			// Same shape as a failed login, deliberately: this must not be a
			// faster way to confirm a password from inside a stolen session.
			httpx.WriteMessage(w, http.StatusUnauthorized, "Incorrect password.")
			return
		}
		d.rateLimiter.Reset(throttleKeys)

		hash, err := password.Hash(newPassword)
		if err != nil {
			d.fail(w, err)
			return
		}
		if _, err := d.pool.Exec(r.Context(), "update users set password_hash = $2 where id = $1",
			actor.ID, hash); err != nil {
			d.fail(w, err)
			return
		}

		s, ok := session.FromContext(r.Context())
		if !ok {
			// Can() just passed on this very request's session, so this is a
			// sweep racing between Middleware and here — not an authorization
			// decision. Same answer the sweep gives any request it catches.
			httpx.WriteMessage(w, http.StatusUnauthorized, expiredSession)
			return
		}

		// EVERY other session goes. Changing a password because someone else
		// may know it accomplishes nothing while their session keeps working…
		if _, err := d.sessStore.DeleteUserExcept(r.Context(), actor.ID, s.ID); err != nil {
			d.fail(w, err)
			return
		}

		// …and this device gets a fresh token for the old one's life, so the
		// person who just changed their password is neither signed out by
		// their own action nor keeps serving on the pre-change credential.
		if _, _, err := d.sessions.Rotate(r.Context(), w, r); err != nil {
			d.fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func findPasswordHash(ctx context.Context, pool *db.Pool, id string) (*string, error) {
	var hash *string
	err := pool.QueryRow(ctx, "select password_hash from users where id = $1", id).Scan(&hash)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return hash, nil
}
