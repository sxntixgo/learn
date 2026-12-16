package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/password"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// The session-lifecycle routes of api/src/routes/auth.ts: refresh, logout,
// logout-all and password. Route order matches the TS file; Register (login.go)
// wires them all.

const noSession = "Not signed in."

const expiredSession = "Your session has expired. Please sign in again."

func registerSessionRoutes(rt *httpx.Router, d *loginDeps) {
	rt.POST("/api/v1/auth/refresh", func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(RefreshCookie)
		if err != nil || c.Value == "" {
			ClearSessionCookies(w)
			httpx.WriteMessage(w, http.StatusUnauthorized, noSession)
			return
		}

		reason, userID, token, expiresAt, _, err := rotateRefreshToken(r.Context(), d.pool, c.Value)
		if err != nil {
			d.fail(w, err)
			return
		}
		if reason != rotateOK {
			// Deliberately one response for unknown, expired, revoked and
			// reuse. A client cannot act differently on them, and telling an
			// attacker which stolen token tripped detection only helps them
			// time the next attempt. (TS logs the reason server-side; Go's
			// plain net/http has no request logger.)
			ClearSessionCookies(w)
			httpx.WriteMessage(w, http.StatusUnauthorized, expiredSession)
			return
		}

		user, err := findUserByID(r.Context(), d.pool, userID)
		if err != nil {
			d.fail(w, err)
			return
		}
		if user == nil {
			ClearSessionCookies(w)
			httpx.WriteMessage(w, http.StatusUnauthorized, expiredSession)
			return
		}

		// Roles are re-read here as well as at login, so the new access token
		// carries the current set rather than a stale claim. (TS checks for an
		// empty set and 401s; that path is unreachable while can() admits only
		// known roles — and the contract suite runs against the TS behavior.)
		roles, err := loadRoles(r.Context(), d.pool, user.ID)
		if err != nil {
			d.fail(w, err)
			return
		}

		accessToken, err := SignAccessToken(d.keys, user.ID, roles, AccessTokenTTLSeconds, time.Now().Unix())
		if err != nil {
			d.fail(w, err)
			return
		}
		SetSessionCookies(w, accessToken, token, expiresAt, time.Now())
		httpx.WriteJSON(w, http.StatusOK, loginResponse{User: *user.toSession(roles)})
	})

	rt.POST("/api/v1/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		// Keyed off the refresh cookie rather than the actor: signing out must
		// work when the access token has already expired, which is precisely
		// when a user reaches for it. An unknown token revokes nothing and
		// still clears — logout is idempotent.
		if c, err := r.Cookie(RefreshCookie); err == nil && c.Value != "" {
			if _, err := revokeSession(r.Context(), d.pool, c.Value); err != nil {
				d.fail(w, err)
				return
			}
		}
		ClearSessionCookies(w)
		w.WriteHeader(http.StatusNoContent)
	})

	rt.POST("/api/v1/auth/logout-all", func(w http.ResponseWriter, r *http.Request) {
		actor := ResolveActor(r, d.keys)

		// Through the policy seam like every other route: an anonymous actor
		// is refused by can(), not by a check written here.
		if !policy.Can(actor, "session:revoke:all", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		families, err := revokeAllForUser(r.Context(), d.pool, actor.ID)
		if err != nil {
			d.fail(w, err)
			return
		}
		meta, _ := json.Marshal(map[string]int{"families": families})
		if _, err := d.pool.Exec(r.Context(),
			`insert into audit_log (actor_id, action, target, meta)
         values ($1, 'auth.logout_all', null, $2::jsonb)`,
			actor.ID, string(meta)); err != nil {
			d.fail(w, err)
			return
		}

		ClearSessionCookies(w)
		w.WriteHeader(http.StatusNoContent)
	})

	rt.POST("/api/v1/auth/password", func(w http.ResponseWriter, r *http.Request) {
		actor := ResolveActor(r, d.keys)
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

		// EVERY other session goes. Changing a password because someone else
		// may know it accomplishes nothing while their session keeps working…
		if _, err := revokeAllForUser(r.Context(), d.pool, actor.ID); err != nil {
			d.fail(w, err)
			return
		}

		// …and a fresh one for this device, so the person who just did it is
		// not signed out by their own action.
		roles, err := loadRoles(r.Context(), d.pool, actor.ID)
		if err != nil {
			d.fail(w, err)
			return
		}
		refreshToken, expiresAt, err := IssueRefreshToken(r.Context(), d.pool, actor.ID, nil)
		if err != nil {
			d.fail(w, err)
			return
		}
		accessToken, err := SignAccessToken(d.keys, actor.ID, roles, AccessTokenTTLSeconds, time.Now().Unix())
		if err != nil {
			d.fail(w, err)
			return
		}
		SetSessionCookies(w, accessToken, refreshToken, expiresAt, time.Now())
		w.WriteHeader(http.StatusNoContent)
	})
}

func findUserByID(ctx context.Context, pool *db.Pool, id string) (*userRow, error) {
	var u userRow
	err := pool.QueryRow(ctx,
		`select id, email, handle, display_name, coalesce(password_hash, '') from users where id = $1`,
		id).
		Scan(&u.ID, &u.Email, &u.Handle, &u.DisplayName, &u.PasswordHash)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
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
