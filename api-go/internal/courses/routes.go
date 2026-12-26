// Package courses serves the course and lesson pages, the list of courses
// somebody sees, and what an owner does with a course: share it with people by
// their username, see how far they are, and hand it on.
package courses

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/access"
	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/content"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// Register adds the course routes to r. The router prefers static segments, so
// /courses/manage is never shadowed by a course with that slug.
func Register(r *httpx.Router, pool *db.Pool) {
	r.GET("/api/v1/courses", httpx.Handle(pool, listHandler))
	r.GET("/api/v1/courses/manage", httpx.Handle(pool, manageListHandler))
	r.GET("/api/v1/courses/:courseSlug", httpx.Handle(pool, courseHandler))
	r.PATCH("/api/v1/courses/:courseSlug", httpx.Handle(pool, transferHandler))
	r.GET("/api/v1/courses/:courseSlug/lessons/:lessonSlug", httpx.Handle(pool, lessonHandler))
	r.DELETE("/api/v1/courses/:courseSlug/enrolments", httpx.Handle(pool, leaveHandler))
	r.GET("/api/v1/courses/:courseSlug/people", httpx.Handle(pool, peopleHandler))
	r.POST("/api/v1/courses/:courseSlug/people", httpx.Handle(pool, shareHandler))
	r.DELETE("/api/v1/courses/:courseSlug/people/:userId", httpx.Handle(pool, unshareHandler))
}

// ── GET /api/v1/courses ─────────────────────────────────────────────────

type courseItem struct {
	Slug        string   `json:"slug"`
	Title       string   `json:"title"`
	Subtitle    *string  `json:"subtitle"`
	Description *string  `json:"description"`
	Tags        []string `json:"tags"`
	ModuleCount int      `json:"moduleCount"`
	LessonCount int      `json:"lessonCount"`
	Owned       bool     `json:"owned"`
	OwnerHandle *string  `json:"ownerHandle"`
}

// listHandler answers the actor's own courses and the ones shared with them.
func listHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	if !policy.Can(actor, "course:list", policy.Resource{}) {
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}

	rows, err := pool.Query(r.Context(), `
      select
        c.slug, c.title, c.subtitle, c.description, c.tags,
        (select count(*) from modules m where m.course_id = c.id and m.archived_at is null)::int as module_count,
        -- a lesson under an archived module is invisible on the detail page,
        -- so it must not be promised by this count either (module_id is NOT NULL)
        (select count(*) from lessons l join modules m on m.id = l.module_id
          where l.course_id = c.id and l.archived_at is null and m.archived_at is null)::int as lesson_count,
        c.owner_id is not distinct from rc.user_id as owned, u.handle as owner_handle
      from readable_courses rc
      join courses c on c.id = rc.course_id
      left join users u on u.id = c.owner_id
      where rc.user_id = $1
      order by c.title`, actor.ID)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[courseItem])
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, items)
	return nil
}

// ── GET /api/v1/courses/manage ──────────────────────────────────────────

type manageSummary struct {
	Slug        string  `json:"slug"`
	Title       string  `json:"title"`
	OwnerID     *string `json:"ownerId"`
	OwnerHandle *string `json:"ownerHandle"`
	People      int     `json:"people"`
}

// manageListHandler answers the courses the actor owns, and to an admin also
// the ones nobody owns: somebody has to hand those on.
func manageListHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	if !policy.Can(actor, "course:list", policy.Resource{}) {
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}

	rows, err := pool.Query(r.Context(), `
      select c.slug, c.title, c.owner_id::text, u.handle,
             (select count(*) from enrollments e
               where e.course_id = c.id and e.status = 'active' and e.user_id is distinct from c.owner_id)::int
      from courses c
      left join users u on u.id = c.owner_id
      where c.owner_id = $1 or (c.owner_id is null and $2)
      order by c.title`, actor.ID, policy.Can(actor, "course:unowned:list", policy.Resource{}))
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[manageSummary])
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, items)
	return nil
}

// ── GET /api/v1/courses/{courseSlug} ────────────────────────────────────

type trackOut struct {
	Key   string  `json:"key"`
	Name  string  `json:"name"`
	Hue   string  `json:"hue"`
	Blurb *string `json:"blurb"`
}

type lessonInModule struct {
	Slug            string  `json:"slug"`
	Title           *string `json:"title"`
	Kind            *string `json:"kind"`
	Position        *int    `json:"position"`
	Track           *string `json:"track"`
	EstimateMinutes *int    `json:"estimateMinutes"`
}

type moduleOut struct {
	Key      string           `json:"key"`
	Title    string           `json:"title"`
	Position int              `json:"position"`
	Lessons  []lessonInModule `json:"lessons"`
}

type courseDetail struct {
	Slug        string      `json:"slug"`
	Title       string      `json:"title"`
	Subtitle    *string     `json:"subtitle"`
	Description *string     `json:"description"`
	Tags        []string    `json:"tags"`
	Tracks      []trackOut  `json:"tracks"`
	Modules     []moduleOut `json:"modules"`
	Owned       bool        `json:"owned"`
	OwnerHandle *string     `json:"ownerHandle"`
}

func courseHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	slug := httpx.Param(r, "courseSlug")

	c, err := access.Find(r.Context(), pool, actor, "course:read", slug)
	if err != nil {
		return err
	}
	out := courseDetail{Slug: c.Slug, Title: c.Title, Owned: c.OwnerID != nil && *c.OwnerID == actor.ID}
	if err := pool.QueryRow(r.Context(), `
      select c.subtitle, c.description, c.tags, u.handle
        from courses c left join users u on u.id = c.owner_id where c.id = $1`, c.ID).
		Scan(&out.Subtitle, &out.Description, &out.Tags, &out.OwnerHandle); err != nil {
		return err
	}

	tracks := []trackOut{}
	trackRows, err := pool.Query(r.Context(),
		"select key, name, hue, blurb from tracks where course_id = $1 order by position", c.ID)
	if err != nil {
		return err
	}
	for trackRows.Next() {
		var t trackOut
		if err := trackRows.Scan(&t.Key, &t.Name, &t.Hue, &t.Blurb); err != nil {
			trackRows.Close()
			return err
		}
		tracks = append(tracks, t)
	}
	trackRows.Close()
	if err := trackRows.Err(); err != nil {
		return err
	}

	// Modules joined to their live lessons in ONE query, manifest order.
	// A module left with zero live lessons keeps its row (left join).
	type modSlot struct{ idx int }
	modules := []moduleOut{}
	byKey := map[string]modSlot{}
	rowRows, err := pool.Query(r.Context(), `
      select
         m.key as module_key, m.title as module_title, m.position as module_position,
         l.slug as lesson_slug, l.title as lesson_title, l.kind as lesson_kind,
         l.position as lesson_position, l.estimate_minutes, t.key as track_key
       from modules m
       left join lessons l on l.module_id = m.id and l.archived_at is null
       left join tracks t on t.id = l.track_id
       where m.course_id = $1 and m.archived_at is null
       order by m.position, l.position`, c.ID)
	if err != nil {
		return err
	}
	for rowRows.Next() {
		var mKey, mTitle string
		var mPosition int
		var lSlug, lTitle, lKind *string
		var lPosition, estimate *int
		var trackKey *string
		if err := rowRows.Scan(&mKey, &mTitle, &mPosition, &lSlug, &lTitle, &lKind,
			&lPosition, &estimate, &trackKey); err != nil {
			rowRows.Close()
			return err
		}
		slot, ok := byKey[mKey]
		if !ok {
			modules = append(modules, moduleOut{Key: mKey, Title: mTitle, Position: mPosition, Lessons: []lessonInModule{}})
			slot = modSlot{idx: len(modules) - 1}
			byKey[mKey] = slot
		}
		if lSlug != nil { // the left join's module-without-lesson row
			modules[slot.idx].Lessons = append(modules[slot.idx].Lessons,
				lessonInModule{Slug: *lSlug, Title: lTitle, Kind: lKind, Position: lPosition, Track: trackKey, EstimateMinutes: estimate})
		}
	}
	rowRows.Close()
	if err := rowRows.Err(); err != nil {
		return err
	}
	slices.SortFunc(modules, func(a, b moduleOut) int { return a.Position - b.Position })

	out.Tracks, out.Modules = tracks, modules
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// ── PATCH /api/v1/courses/{courseSlug} ──────────────────────────────────

// transferHandler gives the course to somebody else. Whoever had it can still
// learn from it; their progress is theirs.
func transferHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	c, err := access.Find(r.Context(), pool, actor, "course:ownership:transfer", httpx.Param(r, "courseSlug"))
	if err != nil {
		return err
	}
	owner, err := namedPerson(r, pool, "owner")
	if err != nil {
		return err
	}

	tx, err := pool.Begin(r.Context())
	if err != nil {
		return err
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck // no-op after Commit
	if c.OwnerID == nil || *c.OwnerID != owner.ID {
		if _, err := tx.Exec(r.Context(), `update courses set owner_id = $2, updated_at = now() where id = $1`, c.ID, owner.ID); err != nil {
			return err
		}
		if c.OwnerID != nil {
			if err := enrol(r.Context(), tx, c.ID, *c.OwnerID); err != nil {
				return err
			}
		}
		if err := insertAudit(r.Context(), tx, actor.ID, "course.ownership_transferred", c.Slug,
			auditMeta{From: c.OwnerID, To: &owner.ID, CourseID: c.ID}); err != nil {
			return err
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, transferResult{Slug: c.Slug, OwnerID: owner.ID, OwnerHandle: owner.Handle})
	return nil
}

type transferResult struct {
	Slug        string `json:"slug"`
	OwnerID     string `json:"ownerId"`
	OwnerHandle string `json:"ownerHandle"`
}

type auditMeta struct {
	From     *string `json:"from"`
	To       *string `json:"to"`
	CourseID string  `json:"courseId"`
}

func insertAudit(ctx context.Context, q db.Querier, actorID, action, target string, meta auditMeta) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err // struct of strings: unreachable
	}
	_, err = q.Exec(ctx,
		`insert into audit_log (actor_id, action, target, meta)
         values ($1, $2, $3, $4::jsonb)`, actorID, action, target, string(raw))
	return err
}

// ── DELETE /api/v1/courses/{courseSlug}/enrolments ──────────────────────

type leaveResult struct {
	Enrolled bool `json:"enrolled"`
}

// leaveHandler takes a shared course off the actor's list. The row stays as
// 'withdrawn', so progress is there again if the course is shared once more.
func leaveHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	c, err := access.Find(r.Context(), pool, actor, "course:leave", httpx.Param(r, "courseSlug"))
	if err != nil {
		return err
	}
	if _, err := withdraw(r.Context(), pool, c.ID, actor.ID); err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, leaveResult{})
	return nil
}

// ── GET /api/v1/courses/{courseSlug}/lessons/{lessonSlug} ───────────────

type prevNext struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

type progressRef struct {
	State        string  `json:"state"`
	LastPosition *string `json:"lastPosition"`
}

type lessonOut struct {
	Slug            string          `json:"slug"`
	Title           string          `json:"title"`
	Kind            string          `json:"kind"`
	Track           *string         `json:"track"`
	EstimateMinutes *int            `json:"estimateMinutes"`
	Blocks          json.RawMessage `json:"blocks"`
	Prev            *prevNext       `json:"prev"`
	Next            *prevNext       `json:"next"`
	Progress        *progressRef    `json:"progress"`
}

type liveLesson struct {
	ID              string
	Slug            string
	Title           string
	Kind            string
	EstimateMinutes *int
	TrackKey        *string
	Blocks          json.RawMessage
}

func lessonHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	slug, lessonSlug := httpx.Param(r, "courseSlug"), httpx.Param(r, "lessonSlug")

	// Before the lesson lookup: a course's lessons must not be found by
	// guessing their slugs.
	f, err := access.Find(r.Context(), pool, actor, "lesson:read", slug)
	if err != nil {
		return err
	}

	// The whole course's live lessons in manifest order — this is what
	// makes prev/next span module boundaries.
	rows, err := pool.Query(r.Context(), `
      select l.id, l.slug, l.title, l.kind, l.estimate_minutes, t.key as track_key, l.blocks
      from lessons l
      join modules m on m.id = l.module_id
      left join tracks t on t.id = l.track_id
      where l.course_id = $1 and l.archived_at is null and m.archived_at is null
      order by m.position, l.position`, f.ID)
	if err != nil {
		return err
	}
	var lessons []liveLesson
	for rows.Next() {
		var l liveLesson
		if err := rows.Scan(&l.ID, &l.Slug, &l.Title, &l.Kind, &l.EstimateMinutes, &l.TrackKey, &l.Blocks); err != nil {
			rows.Close()
			return err
		}
		lessons = append(lessons, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	index := -1
	for i, l := range lessons {
		if l.Slug == lessonSlug {
			index = i
			break
		}
	}
	if index == -1 {
		return httpx.Refuse(http.StatusNotFound, "Lesson not found: "+lessonSlug)
	}
	row := lessons[index]

	// The actor's own progress so the reader can resume; nil uuid matches
	// nothing for an anonymous caller.
	var state string
	var lastPosition *string
	var progress *progressRef
	err = pool.QueryRow(r.Context(),
		"select state, last_position from lesson_progress where user_id = $1 and lesson_id = $2",
		actor.ID, row.ID).Scan(&state, &lastPosition)
	if err == nil {
		progress = &progressRef{State: state, LastPosition: lastPosition}
	} else if err != pgx.ErrNoRows {
		return err
	}

	blocks := json.RawMessage("null") // presentBlocks(null) === null
	if len(row.Blocks) > 0 {
		stripped, sErr := content.StripQuizAnswers(row.Blocks)
		if sErr != nil {
			return sErr
		}
		blocks = stripped
	}

	out := lessonOut{Slug: row.Slug, Title: row.Title, Kind: row.Kind, Track: row.TrackKey,
		EstimateMinutes: row.EstimateMinutes, Blocks: blocks, Progress: progress}
	if index > 0 {
		p := lessons[index-1]
		out.Prev = &prevNext{Slug: p.Slug, Title: p.Title}
	}
	if index < len(lessons)-1 {
		n := lessons[index+1]
		out.Next = &prevNext{Slug: n.Slug, Title: n.Title}
	}

	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}
