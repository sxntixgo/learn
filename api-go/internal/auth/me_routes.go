package auth

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/sxntixgo/gokit/audit"
	"github.com/sxntixgo/gokit/session"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// GET + PATCH /api/v1/me — routes/me.ts's first two routes. The response
// shape is contractual: web reads it field-by-field, so this struct's
// declaration order IS the JSON key order (id, displayName, handle,
// role, hasProfile, timezone, timezoneSource, canChangePassword).

const defaultTimezone = "UTC" // time/timezone.ts DEFAULT_TIMEZONE

// UserExists reports whether userID still names a row in users. A request
// already past its session check can outrun DELETE /me/account (which ends
// the account's sessions on the way out), so every /api/v1/me route must ask
// this of an actor that passed can(): a stale caller is refused exactly as an
// anonymous one is — 403 Forbidden — instead of being answered by whichever
// query happened to be the first to notice the missing row (a 404, a 200 with
// empty data, or a validation message that leaks what a valid body would have
// done).
func UserExists(ctx context.Context, pool *db.Pool, userID string) (bool, error) {
	var one int
	err := pool.QueryRow(ctx, `select 1 from users where id = $1`, userID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

type meResponse struct {
	ID          string  `json:"id"`
	DisplayName *string `json:"displayName"`
	Handle      *string `json:"handle"`
	// 'user' or 'admin': what the shell shows. The API asks can() either way.
	Role string `json:"role"`
	// Whether /api/v1/profiles/{handle} will serve this account, so the shell
	// can decide whether the name is a link without guessing.
	HasProfile bool   `json:"hasProfile"`
	Timezone   string `json:"timezone"`
	// 'set' | 'default': whether the zone above came from the column or from
	// the §15 fallback. The shell shows "choose your timezone" off this, not
	// off a string comparison with "UTC".
	TimezoneSource string `json:"timezoneSource"`
	// Whether to offer the password form: this session began with the
	// account's own password, not at the identity provider.
	CanChangePassword bool `json:"canChangePassword"`
}

type meUserRow struct {
	ID          string
	DisplayName *string
	Handle      *string
	Timezone    *string
	HasPassword bool
}

func registerMeRoutes(rt *httpx.Router, d *loginDeps) {
	rt.GET("/api/v1/me", func(w http.ResponseWriter, r *http.Request) {
		actor := ResolveActor(r, d.pool)

		// The policy question is asked BEFORE the lookup, unlike the other
		// routes here, because on this one the resource IS the actor. With the
		// lookup first, an unauthenticated request fell through to "user not
		// found" for the anonymous uuid — a 404 decided by an accident of
		// query results instead of by can().
		if !policy.Can(actor, "me:read", policy.Resource{UserID: &actor.ID}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		row, err := findMeUser(r.Context(), d.pool, actor.ID)
		if err != nil {
			d.fail(w, err)
			return
		}
		if row == nil { // a token that outlived its account: refused like an anonymous caller
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		httpx.WriteJSON(w, http.StatusOK, row.toMe(r.Context(), actor.Role))
	})

	rt.PATCH("/api/v1/me", func(w http.ResponseWriter, r *http.Request) {
		actor := ResolveActor(r, d.pool)

		if !policy.Can(actor, "me:update", policy.Resource{UserID: &actor.ID}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		// The caller is authorized — and still real — before anything reads the
		// body: a token whose account is gone gets the same refusal an
		// anonymous caller gets, never a validation answer.
		exists, err := UserExists(r.Context(), d.pool, actor.ID)
		if err != nil {
			d.fail(w, err)
			return
		}
		if !exists {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		timezone, present := bodyFields(httpx.BodyOf(r))["timezone"]

		// Validated BEFORE any write: an invalid zone must never reach the
		// database, since every heatmap/streak query downstream keys off this
		// column (design §15).
		if !isValidTimeZone(timezone) {
			httpx.WriteMessage(w, http.StatusBadRequest,
				`Invalid timezone: `+stringifyForMessage(timezone, present)+
					`. Must be a real IANA time zone name (e.g. "America/Denver").`)
			return
		}
		tz := timezone.(string)

		row, err := updateMeTimezone(r.Context(), d.pool, actor.ID, tz)
		if err != nil {
			d.fail(w, err)
			return
		}
		if row == nil { // deleted between the check and the write: same refusal
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		httpx.WriteJSON(w, http.StatusOK, row.toMe(r.Context(), actor.Role))
	})

	// GET /api/v1/me/courses — the nav rail's one-request rollup. The policy
	// question is course:progress:read on the actor themselves (no new action).
	rt.GET("/api/v1/me/courses", func(w http.ResponseWriter, r *http.Request) {
		actor := ResolveActor(r, d.pool)

		if !policy.Can(actor, "course:progress:read", policy.Resource{UserID: &actor.ID}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		exists, err := UserExists(r.Context(), d.pool, actor.ID)
		if err != nil {
			d.fail(w, err)
			return
		}
		if !exists { // a stale token gets the refusal, not an empty rollup
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		rows, err := enrolledCourses(r.Context(), d.pool, actor.ID)
		if err != nil {
			d.fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, rows)
	})

	// DELETE /api/v1/me/account — self-erasure. The submissions contract's
	// grader-deletion test drives this route, so it ships with the Go port
	// even though its own suite (account.test.ts) is a later slice.
	rt.DELETE("/api/v1/me/account", func(w http.ResponseWriter, r *http.Request) {
		actor := ResolveActor(r, d.pool)

		if !policy.Can(actor, "me:delete", policy.Resource{UserID: &actor.ID}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		exists, err := UserExists(r.Context(), d.pool, actor.ID)
		if err != nil {
			d.fail(w, err)
			return
		}
		if !exists { // already erased: refused like an anonymous caller, not a confirmHandle mismatch
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		// Typed confirmation, checked server-side (TS: typeof === 'string'
		// then trim; anything else compares as '').
		confirmHandle := ""
		if raw, ok := bodyFields(httpx.BodyOf(r))["confirmHandle"].(string); ok {
			confirmHandle = strings.TrimSpace(raw)
		}

		var handle *string
		err = d.pool.QueryRow(r.Context(), `select handle from users where id = $1`, actor.ID).Scan(&handle)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) { // TS: rows[0]?.handle ?? null
			d.fail(w, err)
			return
		}

		if handle == nil || *handle == "" || confirmHandle != *handle {
			httpx.WriteMessage(w, http.StatusBadRequest, "confirmHandle must match your own handle")
			return
		}

		// Somebody has to be left who can accept people and change settings.
		var last bool
		if err := d.pool.QueryRow(r.Context(), `
		   select role = 'admin' and not exists (
		          select 1 from users o where o.role = 'admin' and o.status = 'active' and o.id <> u.id)
		     from users u where id = $1`, actor.ID).Scan(&last); err != nil {
			d.fail(w, err)
			return
		}
		if last {
			httpx.WriteMessage(w, http.StatusConflict, "You are the only admin. Make somebody else an admin first.")
			return
		}

		if err := eraseAccount(r.Context(), d.pool, actor.ID); err != nil {
			d.fail(w, err)
			return
		}
		audit.Activity(r.Context(), d.auditSink, audit.Event{
			Type:   audit.ActivityType,
			Action: "user.delete",
			UserID: actor.ID,
			Target: "user:" + *handle,
		})

		// sessions carries no FK to users (gokit's DDL), so an erased
		// account's rows go here explicitly — and End is called for its other
		// half: the row is already gone (expected silence), the cleared cookie
		// is the point.
		if _, err := d.sessStore.DeleteUser(r.Context(), actor.ID); err != nil {
			d.fail(w, err)
			return
		}
		_ = d.sessions.End(r.Context(), w, r)
		w.WriteHeader(http.StatusNoContent)
	})
}

// eraseAccount is me/delete-account.ts: set_config (not interpolation — SET
// takes no bind parameter and this value arrives from a route) marks the
// erasure for the trigger guard, then one delete cascades everything. TS
// ignores whether a row went; 204 answers either way.
func eraseAccount(ctx context.Context, pool *db.Pool, userID string) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	if _, err := tx.Exec(ctx, `select set_config('app.erasing_user', $1, true)`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from users where id = $1`, userID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// meCourseRow is the rail's row; declaration order IS the JSON key order.
type meCourseRow struct {
	Slug             string `json:"slug"`
	Title            string `json:"title"`
	TotalLessons     int    `json:"totalLessons"`
	CompletedLessons int    `json:"completedLessons"`
	Percent          int    `json:"percent"`
}

// enrolledCourses is me.ts's query verbatim — profile/load.ts's loadCourses
// without its completed/in-progress partition, same archived exclusions.
func enrolledCourses(ctx context.Context, pool *db.Pool, userID string) ([]meCourseRow, error) {
	rows, err := pool.Query(ctx, `select c.slug,
        c.title,
        count(l.id)::int                                   as total_lessons,
        count(*) filter (where lp.state = 'complete')::int  as completed_lessons
   from readable_courses rc
   join courses c on c.id = rc.course_id
   left join modules m on m.course_id = c.id and m.archived_at is null
   left join lessons l on l.module_id = m.id and l.archived_at is null
   left join lesson_progress lp on lp.lesson_id = l.id and lp.user_id = $1
  where rc.user_id = $1
  group by c.slug, c.title
  order by c.title`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []meCourseRow{}
	for rows.Next() {
		var row meCourseRow
		if err := rows.Scan(&row.Slug, &row.Title, &row.TotalLessons, &row.CompletedLessons); err != nil {
			return nil, err
		}
		// Same rounding as /courses/:courseSlug/progress and the same 0-of-0
		// guard: a course with no live lessons is 0%, never NaN. (The progress
		// package's helper cannot be reused here — it imports auth.)
		if row.TotalLessons > 0 {
			row.Percent = int(math.Round(float64(row.CompletedLessons) / float64(row.TotalLessons) * 100))
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// toMe is toMeResponse: the §15 UTC fallback fills a null zone, and whoever has
// a handle has a profile. Note `??` vs truthiness kept apart exactly
// as TS has them: an empty-string column would show as "" but still source
// "default".
func (u *meUserRow) toMe(ctx context.Context, role string) meResponse {
	s, _ := session.FromContext(ctx)
	tz := defaultTimezone
	if u.Timezone != nil {
		tz = *u.Timezone
	}
	source := "default"
	if u.Timezone != nil && *u.Timezone != "" {
		source = "set"
	}
	return meResponse{
		ID:             u.ID,
		DisplayName:    u.DisplayName,
		Handle:         u.Handle,
		Role:           role,
		HasProfile:     u.Handle != nil,
		Timezone:       tz,
		TimezoneSource: source,

		CanChangePassword: u.HasPassword && string(s.Data) != ssoSession,
	}
}

func findMeUser(ctx context.Context, pool *db.Pool, id string) (*meUserRow, error) {
	var u meUserRow
	err := pool.QueryRow(ctx,
		`select id, display_name, handle, timezone, password_hash is not null from users where id = $1`, id).
		Scan(&u.ID, &u.DisplayName, &u.Handle, &u.Timezone, &u.HasPassword)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func updateMeTimezone(ctx context.Context, pool *db.Pool, id, timezone string) (*meUserRow, error) {
	var u meUserRow
	err := pool.QueryRow(ctx,
		`update users set timezone = $2 where id = $1
   returning id, display_name, handle, timezone, password_hash is not null`, id, timezone).
		Scan(&u.ID, &u.DisplayName, &u.Handle, &u.Timezone, &u.HasPassword)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// isValidTimeZone is time/timezone.ts: a real IANA identifier or nothing. TS
// asks Intl.supportedValuesOf('timeZone') because Intl would accept "+05:00";
// Go's LoadLocation special-cases "" (→UTC) and "Local", so those two are
// refused by hand and the zone database decides everything else — the same
// set Postgres's AT TIME ZONE resolves against.
func isValidTimeZone(value any) bool {
	name, isStr := value.(string)
	if !isStr || name == "" || name == "Local" {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

// stringifyForMessage is JSON.stringify inside the TS error template: absent
// stringifies to nothing there (the literal word), null stays "null", a zone
// keeps its quotes. Values reach here only through the JSON body parser, so
// Marshal always succeeds on them.
func stringifyForMessage(v any, present bool) string {
	if !present {
		return "undefined"
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "undefined"
	}
	return string(raw)
}
