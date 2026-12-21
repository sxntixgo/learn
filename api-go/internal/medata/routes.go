// Package medata ports the five /me data routes of the retired Node API that
// sit on top of the activity feed and the progression engine: activity,
// heatmap, badges, degrees and export.
//
// They live here rather than in package auth (where GET/PATCH /me and
// /me/courses are registered) because they need profiles' heatmap/streak
// helpers and progression's badge/degree views — and progression imports
// auth through profiles, so auth importing either would close a cycle. The
// HTTP surface is unaffected: same paths, same handlers; only the Go package
// boundary moves.
package medata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"github.com/sxntixgo/learn/api-go/internal/profiles"
	"github.com/sxntixgo/learn/api-go/internal/progression"
)

func Register(r *httpx.Router, pool *db.Pool, keys *auth.Keys) {
	r.GET("/api/v1/me/activity", activityHandler(pool, keys))
	r.GET("/api/v1/me/heatmap", heatmapHandler(pool, keys))
	r.GET("/api/v1/me/badges", badgesHandler(pool, keys))
	r.GET("/api/v1/me/degrees", degreesHandler(pool, keys))
	r.GET("/api/v1/me/export", exportHandler(pool, keys))
}

func fail(w http.ResponseWriter, err error) {
	httpx.WriteError(w, httpx.NewFrameworkError(http.StatusInternalServerError, err.Error()))
}

// jsISO is JS's Date.prototype.toISOString(): UTC, milliseconds, Z — the shape
// every timestamp in this API has.
func jsISO(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// ── GET /api/v1/me/activity ──────────────────────────────────────────────

const (
	defaultActivityLimit = 20
	minActivityLimit     = 1
	maxActivityLimit     = 100
)

// jsNumber is JS's Number(s) for the subset a query param can be: trimmed,
// "" is 0, anything non-finite ("abc", "1e400") reports false so the caller
// takes its default. Exotic literals (hex, Infinity words) land in the same
// "unparseable → default" bucket as "abc", which is all a ?limit/?weeks param
// is pinned to do.
func jsNumber(s string) (float64, bool) {
	t := strings.TrimSpace(s)
	if t == "" {
		return 0, true
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// clampActivityLimit parses and clamps the ?limit= param (me.ts).
func clampActivityLimit(raw string, present bool) int {
	if !present {
		return defaultActivityLimit
	}
	n, ok := jsNumber(raw)
	if !ok {
		return defaultActivityLimit
	}
	return min(maxActivityLimit, max(minActivityLimit, int(math.Floor(n))))
}

type activityRef struct {
	Slug  string  `json:"slug"`
	Title *string `json:"title"`
}

type activityEntry struct {
	Type       string       `json:"type"`
	OccurredAt string       `json:"occurredAt"`
	Course     *activityRef `json:"course"`
	Lesson     *activityRef `json:"lesson"`
}

func activityHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		if !policy.Can(actor, "me:activity:read", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		exists, err := auth.UserExists(r.Context(), pool, actor.ID)
		if err != nil {
			fail(w, err)
			return
		}
		if !exists { // a stale token gets the refusal, not an empty feed
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		raw, present := r.URL.Query()["limit"]
		limit := clampActivityLimit(firstOrEmpty(raw), present)

		rows, err := pool.Query(r.Context(),
			`select
         ae.type,
         ae.occurred_at,
         c.slug as course_slug, c.title as course_title,
         l.slug as lesson_slug, l.title as lesson_title
       from activity_events ae
       left join courses c on c.id = ae.course_id
       left join lessons l on l.id = ae.lesson_id
       where ae.user_id = $1
       order by ae.occurred_at desc
       limit $2`, actor.ID, limit)
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()

		out := []activityEntry{}
		for rows.Next() {
			var (
				typ                     string
				occurredAt              time.Time
				courseSlug, courseTitle *string
				lessonSlug, lessonTitle *string
			)
			if err := rows.Scan(&typ, &occurredAt, &courseSlug, &courseTitle, &lessonSlug, &lessonTitle); err != nil {
				fail(w, err)
				return
			}
			e := activityEntry{Type: typ, OccurredAt: jsISO(occurredAt)}
			if courseSlug != nil { // TS: row.course_slug !== null ? {...} : null
				e.Course = &activityRef{Slug: *courseSlug, Title: courseTitle}
			}
			if lessonSlug != nil {
				e.Lesson = &activityRef{Slug: *lessonSlug, Title: lessonTitle}
			}
			out = append(out, e)
		}
		if err := rows.Err(); err != nil {
			fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, out)
	}
}

func firstOrEmpty(vs []string) string {
	if len(vs) == 0 {
		return ""
	}
	return vs[0]
}

// ── GET /api/v1/me/heatmap ───────────────────────────────────────────────

const (
	minHeatmapWeeks     = 1
	maxHeatmapWeeks     = 53
	defaultHeatmapWeeks = 53
)

// clampWeeks parses and clamps the ?weeks= param (activity/heatmap.ts).
func clampWeeks(raw string, present bool) int {
	if !present {
		return defaultHeatmapWeeks
	}
	n, ok := jsNumber(raw)
	if !ok {
		return defaultHeatmapWeeks
	}
	return min(maxHeatmapWeeks, max(minHeatmapWeeks, int(math.Floor(n))))
}

type heatmapOut struct {
	Timezone       string                `json:"timezone"`
	TimezoneSource string                `json:"timezoneSource"`
	Days           []profiles.HeatmapDay `json:"days"`
	MaxCount       int                   `json:"maxCount"`
	CurrentStreak  int                   `json:"currentStreak"`
	LongestStreak  int                   `json:"longestStreak"`
}

func heatmapHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		if !policy.Can(actor, "me:heatmap:read", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		var timezone *string
		err := pool.QueryRow(r.Context(), `select timezone from users where id = $1`, actor.ID).Scan(&timezone)
		if errors.Is(err, pgx.ErrNoRows) { // a stale token gets the refusal, not an empty heatmap
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		if err != nil {
			fail(w, err)
			return
		}
		tz := "UTC" // time/timezone.ts DEFAULT_TIMEZONE; profiles/load.go uses the same literal
		source := "default"
		if timezone != nil && *timezone != "" {
			tz = *timezone
			source = "set"
		}

		raw, present := r.URL.Query()["weeks"]
		weeks := clampWeeks(firstOrEmpty(raw), present)
		now := time.Now()
		todayKey, err := profiles.LocalDateKey(now, tz)
		if err != nil {
			fail(w, err)
			return
		}
		windowStartKey, err := profiles.LocalDateKey(now.Add(-time.Duration(weeks)*7*24*time.Hour), tz)
		if err != nil {
			fail(w, err)
			return
		}

		// Design §15: bucketing happens in Postgres via `occurred_at AT TIME
		// ZONE $tz`; the WHERE bound converts the local window start back to a
		// UTC instant so the (user_id, occurred_at) index applies. Correctness
		// comes from the GROUP BY alone — this is an optimization.
		rows, err := pool.Query(r.Context(),
			`select
         (occurred_at at time zone $2)::date::text as local_date,
         count(*)::int as cnt
       from activity_events
       where user_id = $1
         and occurred_at >= ($3::date)::timestamp at time zone $2
       group by local_date`, actor.ID, tz, windowStartKey)
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()
		counts := map[string]int{}
		for rows.Next() {
			var date string
			var cnt int
			if err := rows.Scan(&date, &cnt); err != nil {
				fail(w, err)
				return
			}
			counts[date] = cnt
		}
		if err := rows.Err(); err != nil {
			fail(w, err)
			return
		}

		days := profiles.BuildHeatmapDays(counts, weeks, todayKey)
		maxCount := 0
		for _, d := range days {
			maxCount = max(maxCount, d.Count)
		}

		// Streaks from the FULL history (design §10): a streak older than the
		// window is still a real streak, so this deliberately does not reuse
		// the windowed counts above.
		current, longest, err := profiles.LoadStreaks(r.Context(), pool, actor.ID, tz, now)
		if err != nil {
			fail(w, err)
			return
		}

		httpx.WriteJSON(w, http.StatusOK, heatmapOut{
			Timezone:       tz,
			TimezoneSource: source,
			Days:           days,
			MaxCount:       maxCount,
			CurrentStreak:  current,
			LongestStreak:  longest,
		})
	}
}

// ── GET /api/v1/me/badges · GET /api/v1/me/degrees ──────────────────────

// Both take one pooled connection rather than querying the pool directly:
// the view loads several bundles in sequence and they must all see the same
// snapshot of the world, which separate pool checkouts cannot promise (me.ts).
func badgesHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		if !policy.Can(actor, "me:badges:read", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		exists, err := auth.UserExists(r.Context(), pool, actor.ID)
		if err != nil {
			fail(w, err)
			return
		}
		if !exists { // a stale token gets the refusal, not an empty list
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		conn, err := pool.Acquire(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		defer conn.Release()

		views, err := progression.ListBadgeProgress(r.Context(), conn, actor.ID)
		if err != nil {
			fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, views)
	}
}

func degreesHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		if !policy.Can(actor, "me:degrees:read", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		exists, err := auth.UserExists(r.Context(), pool, actor.ID)
		if err != nil {
			fail(w, err)
			return
		}
		if !exists { // a stale token gets the refusal, not an empty list
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		conn, err := pool.Acquire(r.Context())
		if err != nil {
			fail(w, err)
			return
		}
		defer conn.Release()

		views, err := progression.ListDegreeProgress(r.Context(), conn, actor.ID)
		if err != nil {
			fail(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, views)
	}
}

// ── GET /api/v1/me/export ────────────────────────────────────────────────

// exportAccount is me/export.ts: everything the instance holds about one
// account. The profile columns are listed explicitly — users also holds
// password_hash, and a select * here would put it in a file the account
// holder downloads. Collections come back AS STORED, under their SQL column
// names, in query order.
const exportProfileSQL = `
  select id, handle, display_name, email, bio, timezone, created_at
    from users
   where id = $1
`

type exportCollection struct {
	key string
	sql string
}

var exportCollections = []exportCollection{
	{"enrolments", `select c.slug as course_slug, e.status, e.enrolled_at
            from enrollments e join courses c on c.id = e.course_id
           where e.user_id = $1 order by e.enrolled_at`},
	{"progress", `select l.slug as lesson_slug, p.state, p.completed_at, p.last_position, p.seconds_spent, p.updated_at
            from lesson_progress p join lessons l on l.id = p.lesson_id
           where p.user_id = $1 order by p.updated_at`},
	{"quizAttempts", `select l.slug as lesson_slug, q.*
            from quiz_attempts q join lessons l on l.id = q.lesson_id
           where q.user_id = $1 order by q.created_at`},
	{"submissions", `select l.slug as lesson_slug, s.id, s.status, s.snapshot, s.snapshot_hash,
                 s.submitted_at, s.returned_at, s.created_at, s.updated_at
            from exercise_submissions s join lessons l on l.id = s.lesson_id
           where s.user_id = $1 order by s.created_at`},
	{"badges", `select b.slug, b.title, ub.awarded_at
            from user_badges ub join badges b on b.id = ub.badge_id
           where ub.user_id = $1 order by ub.awarded_at`},
	{"degrees", `select d.slug, d.title, ud.awarded_at
            from user_degrees ud join degrees d on d.id = ud.degree_id
           where ud.user_id = $1 order by ud.awarded_at`},
	{"activity", `select type, occurred_at, meta from activity_events
           where user_id = $1 order by occurred_at`},
}

// Standard PostgreSQL type OIDs (pgx keeps its own copies unexported).
const (
	oidJSON  = 114
	oidJSONB = 3802
	oidUUID  = 2950
)

type exportProfile struct {
	ID          string   `json:"id"`
	Handle      *string  `json:"handle"`
	DisplayName *string  `json:"displayName"`
	Email       *string  `json:"email"`
	Bio         *string  `json:"bio"`
	Timezone    *string  `json:"timezone"`
	CreatedAt   string   `json:"createdAt"`
	Roles       []string `json:"roles"`
}

type accountExport struct {
	ExportedAt   string        `json:"exportedAt"`
	Profile      exportProfile `json:"profile"`
	Enrolments   []orderedRow  `json:"enrolments"`
	Progress     []orderedRow  `json:"progress"`
	QuizAttempts []orderedRow  `json:"quizAttempts"`
	Submissions  []orderedRow  `json:"submissions"`
	Badges       []orderedRow  `json:"badges"`
	Degrees      []orderedRow  `json:"degrees"`
	Activity     []orderedRow  `json:"activity"`
}

func exportHandler(pool *db.Pool, keys *auth.Keys) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, keys)
		if !policy.Can(actor, "me:export", policy.SelfContext(actor.ID)) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		var (
			id                         string
			handle, displayName, email *string
			bio, timezone              *string
			createdAt                  time.Time
		)
		err := pool.QueryRow(r.Context(), exportProfileSQL, actor.ID).
			Scan(&id, &handle, &displayName, &email, &bio, &timezone, &createdAt)
		if errors.Is(err, pgx.ErrNoRows) { // TS: if (!row) return null → the route 403s
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		if err != nil {
			fail(w, err)
			return
		}

		roleRows, err := pool.Query(r.Context(), `select role from user_roles where user_id = $1 order by role`, actor.ID)
		if err != nil {
			fail(w, err)
			return
		}
		roles := []string{}
		for roleRows.Next() {
			var role string
			if err := roleRows.Scan(&role); err != nil {
				roleRows.Close()
				fail(w, err)
				return
			}
			roles = append(roles, role)
		}
		roleRows.Close()
		if err := roleRows.Err(); err != nil {
			fail(w, err)
			return
		}

		out := accountExport{
			ExportedAt: jsISO(time.Now()),
			Profile: exportProfile{
				ID: id, Handle: handle, DisplayName: displayName, Email: email,
				Bio: bio, Timezone: timezone, CreatedAt: jsISO(createdAt), Roles: roles,
			},
		}
		targets := []*[]orderedRow{
			&out.Enrolments, &out.Progress, &out.QuizAttempts, &out.Submissions,
			&out.Badges, &out.Degrees, &out.Activity,
		}
		for i, c := range exportCollections {
			rows, err := collectExportRows(r.Context(), pool, c.sql, actor.ID)
			if err != nil {
				fail(w, err)
				return
			}
			*targets[i] = rows
		}

		w.Header().Set("content-disposition", `attachment; filename="learn-app-export.json"`)
		httpx.WriteJSON(w, http.StatusOK, out)
	}
}

// orderedRow is one result row kept in COLUMN ORDER: pg's result.rows are
// objects whose key order is the query's, and json.Marshal of a Go map would
// sort them.
type orderedRow struct{ cols []exportCol }

type exportCol struct {
	name string
	val  any
}

func (o orderedRow) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, c := range o.cols {
		if i > 0 {
			buf.WriteByte(',')
		}
		key, err := json.Marshal(c.name)
		if err != nil {
			return nil, err
		}
		buf.Write(key)
		buf.WriteByte(':')
		val, err := json.Marshal(c.val)
		if err != nil {
			return nil, err
		}
		buf.Write(val)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func collectExportRows(ctx context.Context, pool *db.Pool, sql, userId string) ([]orderedRow, error) {
	rows, err := pool.Query(ctx, sql, userId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	flds := rows.FieldDescriptions()
	out := []orderedRow{}
	for rows.Next() {
		vals := make([]any, len(flds))
		ptrs := make([]any, len(flds))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := orderedRow{cols: make([]exportCol, len(flds))}
		for i, f := range flds {
			row.cols[i] = exportCol{name: string(f.Name), val: exportValue(uint32(f.DataTypeOID), vals[i])}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// exportValue maps a scanned value to its JSON form the way node-postgres +
// Fastify would: dates become ISO strings, jsonb stays an object, uuid stays
// text. numeric comes back as a NUMBER here where pg returns its string —
// nothing in the contract reads that field's type, and a number is the more
// faithful rendering of "as stored" anyway.
func exportValue(dataTypeOID uint32, v any) any {
	switch x := v.(type) {
	case nil:
		return nil
	case time.Time:
		return jsISO(x)
	case []byte:
		if dataTypeOID == oidJSON || dataTypeOID == oidJSONB {
			return json.RawMessage(x)
		}
		return string(x) // bytea would be base64 in pg; no export column is one today
	case [16]byte:
		return formatUUID(x)
	default:
		return v
	}
}

func formatUUID(b [16]byte) string {
	const hexDigits = "0123456789abcdef"
	out := make([]byte, 36)
	pos := 0
	for i, x := range b {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out[pos] = '-'
			pos++
		}
		out[pos] = hexDigits[x>>4]
		out[pos+1] = hexDigits[x&0xf]
		pos += 2
	}
	return string(out)
}
