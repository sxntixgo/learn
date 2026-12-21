// Package progress ports internal/progress: the per-lesson progress
// upsert and the course progress rollup. Queries, check order and messages
// are ported row-for-row — including the idempotence rules (seconds_spent
// replaces, completed_at never moves once set, the activity event fires only
// on the transition into complete).
//
// evaluateAndAward (design §9.3) runs here too: inside the same transaction,
// after the activity event, so a completion is evaluated against facts that
// already include it (progression.EvaluateAndAward).
package progress

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
	"github.com/sxntixgo/learn/api-go/internal/progression"
)

// Register adds the progress routes to r (progress.ts's two registrations).
func Register(r *httpx.Router, pool *db.Pool, keys *auth.Keys) {
	r.POST("/api/v1/courses/:courseSlug/lessons/:lessonSlug/progress", writeHandler(pool, keys))
	r.GET("/api/v1/courses/:courseSlug/progress", readHandler(pool, keys))
}

func fail(w http.ResponseWriter, err error) {
	httpx.WriteError(w, httpx.NewFrameworkError(http.StatusInternalServerError, err.Error()))
}

// ── POST /api/v1/courses/{courseSlug}/lessons/{lessonSlug}/progress ─────

type awardedNotice = progression.Notice

func noAwards() awardedNotice { return progression.NoAwards() } // progress.ts's noAwards()

// response key order = ProgressWriteRow (the RETURNING aliases) then awarded.
type writeOut struct {
	State        string        `json:"state"`
	LastPosition *string       `json:"lastPosition"`
	SecondsSpent int           `json:"secondsSpent"`
	CompletedAt  *time.Time    `json:"completedAt"`
	UpdatedAt    time.Time     `json:"updatedAt"`
	Awarded      awardedNotice `json:"awarded"`
}

func writeHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		courseSlug, lessonSlug := httpx.Param(r, "courseSlug"), httpx.Param(r, "lessonSlug")
		body := bodyFields(httpx.BodyOf(r)) // request.body ?? {}

		// Body validation comes BEFORE every lookup: an invalid state is 400
		// even for a course that does not exist (progress.ts's order).
		if raw, ok := body["state"]; ok {
			s, isString := raw.(string)
			if !isString || (s != "in_progress" && s != "complete") {
				httpx.WriteMessage(w, http.StatusBadRequest, "Invalid state: "+jsString(raw))
				return
			}
		}
		if raw, ok := body["secondsSpent"]; ok && !isJSSecondsInteger(raw) {
			httpx.WriteMessage(w, http.StatusBadRequest, "secondsSpent must be a non-negative integer")
			return
		}

		var courseId string
		var ownerID *string
		var visibility string
		err := pool.QueryRow(r.Context(), "select id, owner_id, visibility from courses where slug = $1", courseSlug).
			Scan(&courseId, &ownerID, &visibility)
		if err == pgx.ErrNoRows {
			httpx.WriteMessage(w, http.StatusNotFound, "Course not found: "+courseSlug)
			return
		}
		if err != nil {
			fail(w, err)
			return
		}
		// §12's two doors apply here too: a hidden course the actor cannot
		// discover is absent to this route — it takes no writes by slug.
		if visibility == "hidden" && !policy.Discoverable(actor, ownerID, visibility) {
			httpx.WriteMessage(w, http.StatusNotFound, "Course not found: "+courseSlug)
			return
		}

		var lesson struct{ id, slug, kind string }
		err = pool.QueryRow(r.Context(), `
      select l.id, l.slug, l.kind
      from lessons l
      join modules m on m.id = l.module_id
      where l.course_id = $1 and l.slug = $2 and l.archived_at is null and m.archived_at is null`,
			courseId, lessonSlug).Scan(&lesson.id, &lesson.slug, &lesson.kind)
		if err == pgx.ErrNoRows {
			httpx.WriteMessage(w, http.StatusNotFound, "Lesson not found: "+lessonSlug)
			return
		}
		if err != nil {
			fail(w, err)
			return
		}

		// `userId` is the ownership context for a user-scoped action (§5: a
		// student tracks OWN progress); every write below keys off actor.id
		// too, so the two can never disagree.
		if !policy.Can(actor, "lesson:progress:write", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		// Design §9.1: only kind 'lesson' completes by direct student action;
		// exercises and quizzes complete through their own mechanisms.
		if state, isString := body["state"].(string); isString && state == "complete" && lesson.kind != "lesson" {
			httpx.WriteMessage(w, http.StatusConflict,
				`Only lessons of kind "lesson" can be marked complete directly; this lesson is kind "`+
					lesson.kind+`", which completes through its own mechanism, not this endpoint.`)
			return
		}

		// Body params, exactly as progress.ts derives them: seconds_spent
		// needs TWO params because 0 (the insert default) is not a safe
		// coalesce fallback on the update branch.
		newStateBody, hasState := body["state"].(string)
		lastPosition, _ := bodyString(body, "lastPosition") // JS: body.lastPosition ?? null — absent and null both → NULL
		var secondsInsert int
		var secondsUpdate any
		if raw, ok := body["secondsSpent"]; ok {
			n, _ := strconv.ParseFloat(string(raw.(json.Number)), 64)
			secondsInsert = int(n)
			secondsUpdate = secondsInsert
		}

		tx, err := pool.Begin(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		defer tx.Rollback(r.Context()) // no-op after Commit

		// Lock (if present) and read the current state first — this is what
		// makes completion idempotent (design §6): a repeated request sees
		// wasComplete and emits no second activity row, while the upsert
		// leaves exactly one lesson_progress row either way.
		var existingState *string
		err = tx.QueryRow(r.Context(),
			"select state from lesson_progress where user_id = $1 and lesson_id = $2 for update",
			actor.ID, lesson.id).Scan(&existingState)
		if err == pgx.ErrNoRows {
			existingState = nil
		} else if err != nil {
			fail(w, err)
			return
		}
		wasComplete := existingState != nil && *existingState == "complete"

		newState := "in_progress"
		if existingState != nil {
			newState = *existingState
		}
		if hasState {
			newState = newStateBody
		}

		var out writeOut
		err = tx.QueryRow(r.Context(), `
      insert into lesson_progress
         (user_id, lesson_id, state, last_position, seconds_spent, completed_at, updated_at)
       values
         ($1, $2, $3, $4, $5, case when $3 = 'complete' then now() else null end, now())
       on conflict (user_id, lesson_id) do update set
         state = excluded.state,
         last_position = coalesce($4, lesson_progress.last_position),
         seconds_spent = coalesce($6, lesson_progress.seconds_spent),
         completed_at = case
           when excluded.state = 'complete' then coalesce(lesson_progress.completed_at, now())
           else null
         end,
         updated_at = now()
       returning
         state,
         last_position as "lastPosition",
         seconds_spent as "secondsSpent",
         completed_at as "completedAt",
         updated_at as "updatedAt"`,
			actor.ID, lesson.id, newState, lastPosition, secondsInsert, secondsUpdate).
			Scan(&out.State, &out.LastPosition, &out.SecondsSpent, &out.CompletedAt, &out.UpdatedAt)
		if err != nil {
			fail(w, err)
			return
		}

		out.Awarded = noAwards()

		if newState == "complete" && !wasComplete {
			if _, err := tx.Exec(r.Context(),
				`insert into activity_events (user_id, type, course_id, lesson_id, meta)
         values ($1, 'lesson_completed', $2, $3, '{}'::jsonb)`,
				actor.ID, courseId, lesson.id); err != nil {
				fail(w, err)
				return
			}
			// §9.3: same tx, after the event — the evaluation's facts see this
			// completion (progress.ts's evaluateAndAward).
			notice, err := progression.EvaluateAndAward(r.Context(), tx, actor.ID, progression.TriggerLessonCompleted)
			if err != nil {
				fail(w, err)
				return
			}
			out.Awarded = notice
		}

		if err := tx.Commit(r.Context()); err != nil {
			fail(w, err)
			return
		}

		httpx.WriteJSON(w, http.StatusOK, out)
	}
}

// ── GET /api/v1/courses/{courseSlug}/progress ───────────────────────────

type lessonProgressOut struct {
	Slug  string `json:"slug"`
	Kind  string `json:"kind"`
	State string `json:"state"`
}

type courseProgressOut struct {
	TotalLessons     int                 `json:"totalLessons"`
	CompletedLessons int                 `json:"completedLessons"`
	Percent          int                 `json:"percent"`
	Lessons          []lessonProgressOut `json:"lessons"`
}

func readHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		courseSlug := httpx.Param(r, "courseSlug")

		var courseId string
		var ownerID *string
		var visibility string
		err := pool.QueryRow(r.Context(), "select id, owner_id, visibility from courses where slug = $1", courseSlug).
			Scan(&courseId, &ownerID, &visibility)
		if err == pgx.ErrNoRows {
			httpx.WriteMessage(w, http.StatusNotFound, "Course not found: "+courseSlug)
			return
		}
		if err != nil {
			fail(w, err)
			return
		}
		// The rollup discloses the course's lesson list — so it hides a hidden
		// course exactly like the detail route does (§12), before policy.
		if visibility == "hidden" && !policy.Discoverable(actor, ownerID, visibility) {
			httpx.WriteMessage(w, http.StatusNotFound, "Course not found: "+courseSlug)
			return
		}

		// This route reports the ACTOR's own progress (the query filters
		// lp.user_id = actor.id), so the subject is the actor; another
		// student's progress is reachable only through
		// course:students:progress:read, a different action.
		if !policy.Can(actor, "course:progress:read", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		// Archived lessons are excluded by the WHERE clause and archived
		// modules by the JOIN condition — same visibility rule as courses.ts.
		rows, err := pool.Query(r.Context(), `
      select l.slug, l.kind, lp.state
      from lessons l
      join modules m on m.id = l.module_id
      left join lesson_progress lp on lp.lesson_id = l.id and lp.user_id = $2
      where l.course_id = $1 and l.archived_at is null and m.archived_at is null
      order by m.position, l.position`, courseId, actor.ID)
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()

		out := courseProgressOut{Lessons: []lessonProgressOut{}} // never null on the wire
		for rows.Next() {
			var l lessonProgressOut
			var state *string
			if err := rows.Scan(&l.Slug, &l.Kind, &state); err != nil {
				fail(w, err)
				return
			}
			l.State = "not_started" // row.state ?? 'not_started'
			if state != nil {
				l.State = *state
			}
			out.Lessons = append(out.Lessons, l)
			out.TotalLessons++
			if l.State == "complete" {
				out.CompletedLessons++
			}
		}
		if err := rows.Err(); err != nil {
			fail(w, err)
			return
		}

		out.Percent = progressPercent(out.CompletedLessons, out.TotalLessons)
		httpx.WriteJSON(w, http.StatusOK, out)
	}
}

// ── pure helpers (unit-tested in helpers_test.go) ───────────────────────

// progressPercent is Math.round((completed / total) * 100), 0 for an empty
// course. JS rounds half toward +∞ and Go's math.Round away from zero — the
// counts here are never negative, so they agree.
func progressPercent(completed, total int) int {
	if total == 0 {
		return 0
	}
	return int(math.Round(float64(completed) / float64(total) * 100))
}

// jsString is String(v) for the JSON values a request body can carry; it
// formats the Invalid-state refusal exactly as progress.ts interpolates it.
func jsString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case json.Number:
		return x.String() // JSON.parse + String round-trips the literal
	case bool:
		if x {
			return "true"
		}
		return "false"
	case map[string]any:
		return "[object Object]"
	case []any:
		parts := make([]string, len(x)) // Array.prototype.join with String() parts
		for i, e := range x {
			parts[i] = jsString(e)
		}
		return strings.Join(parts, ",")
	default:
		return "[object Object]"
	}
}

// isJSSecondsInteger is Number.isInteger(v) && v >= 0 over a json.Number body.
func isJSSecondsInteger(v any) bool {
	n, ok := v.(json.Number)
	if !ok {
		return false // strings, null, booleans, objects: not numbers at all
	}
	f, err := strconv.ParseFloat(n.String(), 64)
	if err != nil || f < 0 {
		return false
	}
	return f == math.Trunc(f) && !strings.ContainsAny(n.String(), "nNi") // NaN/Inf literals are not JSON anyway
}

// bodyFields/bodyString read the parsed request body the way `body ?? {}` and
// property access do in TS: an absent key, a non-object body — all benign.
func bodyFields(b httpx.Body) map[string]any {
	if m, ok := b.Value.(map[string]any); ok {
		return m
	}
	return map[string]any{} // request.body ?? {}
}

func bodyString(body map[string]any, key string) (*string, bool) {
	raw, ok := body[key]
	if !ok || raw == nil {
		return nil, false // `body.x ?? null` — absent and null both → SQL NULL
	}
	s, isString := raw.(string)
	if !isString {
		v := jsString(raw) // a non-string still reaches the text column as its String()
		return &v, true    // (progress.ts passes it through unvalidated; pg would refuse an object — so do we keep it literal)
	}
	return &s, true
}
