// Package courses ports internal/courses: the catalog, course and
// lesson pages, the owner/operator manage views, self-service enrolment and
// the publish/transfer PATCH. Queries, check order and response shapes are
// ported row-for-row from the TS source — including its quirks (the catalog's
// lesson_count counts archived modules' lessons; manage denies with 404).
package courses

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/content"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// Register adds the course routes to r. The httpx router prefers static
// segments over params, so /courses/manage can never be shadowed by a course
// literally slugged "manage" (find-my-way's rule, ported in G2).
func Register(r *httpx.Router, pool *db.Pool) {
	r.GET("/api/v1/courses", httpx.Handle(pool, catalogHandler))
	r.GET("/api/v1/courses/manage", httpx.Handle(pool, manageListHandler))
	r.GET("/api/v1/courses/:courseSlug", httpx.Handle(pool, courseHandler))
	r.PATCH("/api/v1/courses/:courseSlug", httpx.Handle(pool, patchCourseHandler))
	r.GET("/api/v1/courses/:courseSlug/manage", httpx.Handle(pool, manageDetailHandler))
	r.GET("/api/v1/courses/:courseSlug/lessons/:lessonSlug", httpx.Handle(pool, lessonHandler))
	r.POST("/api/v1/courses/:courseSlug/enrolments", httpx.Handle(pool, enrolHandler))
	r.DELETE("/api/v1/courses/:courseSlug/enrolments", httpx.Handle(pool, unenrolHandler))
}

type courseRow struct {
	ID          string
	Slug        string
	Title       string
	Subtitle    *string
	Description *string
	Tags        []string
	OwnerID     *string
	Visibility  string
}

// isAdmin is courses.ts's isAdmin: an operator account. Used only AFTER
// can() has admitted the actor — it decides "own rows" vs "every row", never
// substitutes for the policy call.
func isAdmin(actor policy.Actor) bool { return slices.Contains(actor.Roles, "admin") }

// policyContext: the two database facts every visibility-aware policy
// question needs (design §12, migrations 0007/0008).
func policyContext(ownerID *string, visibility string) policy.Resource {
	return policy.Resource{Course: &policy.Course{OwnerID: ownerID, Visibility: visibility}}
}

// ownershipContext is the ownerId-only form used by course:visibility:set,
// course:ownership:transfer and course:manage:read in the TS source.
func ownershipContext(ownerID *string) policy.Resource {
	return policy.Resource{Course: &policy.Course{OwnerID: ownerID}}
}

// isDiscoverable: may this course's EXISTENCE be disclosed to actor at all —
// the two doors of design §12, course:read (browsing student) or
// course:manage:read (settings screen), neither of which exists → 404.
func isDiscoverable(actor policy.Actor, ownerID *string, visibility string) bool {
	return policy.Discoverable(actor, ownerID, visibility)
}

// loadCourse fetches the full CourseRow by slug; (nil, nil) is the 404 case.
func loadCourse(ctx context.Context, pool *db.Pool, slug string) (*courseRow, error) {
	var c courseRow
	err := pool.QueryRow(ctx,
		`select id, slug, title, subtitle, description, tags, owner_id, visibility from courses where slug = $1`,
		slug).Scan(&c.ID, &c.Slug, &c.Title, &c.Subtitle, &c.Description, &c.Tags, &c.OwnerID, &c.Visibility)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

type courseFacts struct {
	ID         string
	OwnerID    *string
	Visibility string
}

// loadCourseFacts is the slim `select id, owner_id, visibility` the enrolment
// and lesson routes select.
func loadCourseFacts(ctx context.Context, pool *db.Pool, slug string) (*courseFacts, error) {
	var f courseFacts
	err := pool.QueryRow(ctx, "select id, owner_id, visibility from courses where slug = $1", slug).
		Scan(&f.ID, &f.OwnerID, &f.Visibility)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &f, nil
}

// ── GET /api/v1/courses ─────────────────────────────────────────────────

type catalogItem struct {
	Slug        string   `json:"slug"`
	Title       string   `json:"title"`
	Subtitle    *string  `json:"subtitle"`
	Description *string  `json:"description"`
	Tags        []string `json:"tags"`
	ModuleCount int      `json:"moduleCount"`
	LessonCount int      `json:"lessonCount"`
	Visibility  string   `json:"visibility"`
}

func catalogHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)

	// The FLOOR check: a list response has no single natural resource, so
	// the resource is omitted. An actor failing it never reaches the query.
	if !policy.Can(actor, "course:list", policy.Resource{}) {
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}

	rows, err := pool.Query(r.Context(), `
      select
        c.slug, c.title, c.subtitle, c.description, c.tags, c.owner_id, c.visibility,
        (select count(*) from modules m where m.course_id = c.id and m.archived_at is null)::int as module_count,
        -- a lesson under an archived module is invisible on the detail page,
        -- so it must not be promised by this count either (module_id is NOT NULL)
        (select count(*) from lessons l join modules m on m.id = l.module_id
          where l.course_id = c.id and l.archived_at is null and m.archived_at is null)::int as lesson_count
      from courses c
      order by c.title`)
	if err != nil {
		return err
	}
	defer rows.Close()

	items := []catalogItem{} // never null on the wire
	for rows.Next() {
		var it catalogItem
		var ownerID *string
		if err := rows.Scan(&it.Slug, &it.Title, &it.Subtitle, &it.Description,
			&it.Tags, &ownerID, &it.Visibility, &it.ModuleCount, &it.LessonCount); err != nil {
			return err
		}
		// §12's catalog filter, row by row: open/restricted for any
		// student; hidden only through course:read's ownership bypass.
		if policy.Can(actor, "course:read", policyContext(ownerID, it.Visibility)) {
			items = append(items, it)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, items)
	return nil
}

// ── GET /api/v1/courses/manage ──────────────────────────────────────────

type manageSummary struct {
	Slug        string  `json:"slug"`
	Title       string  `json:"title"`
	Visibility  string  `json:"visibility"`
	OwnerID     *string `json:"ownerId"`
	OwnerHandle *string `json:"ownerHandle"`
}

func manageListHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)

	// course:manage:list is a role floor (teacher or admin at all). A
	// denial is 404 — this listing is not a screen for anyone it refuses.
	if !policy.Can(actor, "course:manage:list", policy.Resource{}) {
		return httpx.Refuse(http.StatusNotFound, "Not found")
	}

	var scope any // a teacher's own rows, or every row for an admin
	if !isAdmin(actor) {
		scope = actor.ID
	}
	rows, err := pool.Query(r.Context(), `
      select c.slug, c.title, c.owner_id, u.handle as owner_handle, c.visibility
      from courses c
      left join users u on u.id = c.owner_id
      where ($1::uuid is null or c.owner_id = $1::uuid)
      order by c.title`, scope)
	if err != nil {
		return err
	}
	defer rows.Close()

	items := []manageSummary{}
	for rows.Next() {
		var s manageSummary
		if err := rows.Scan(&s.Slug, &s.Title, &s.OwnerID, &s.OwnerHandle, &s.Visibility); err != nil {
			return err
		}
		items = append(items, s)
	}
	if err := rows.Err(); err != nil {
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
	Visibility  string      `json:"visibility"`
	Enrolled    bool        `json:"enrolled"`
	CanPublish  bool        `json:"canPublish"`
}

func courseHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	slug := httpx.Param(r, "courseSlug")

	c, err := loadCourse(r.Context(), pool, slug)
	if err != nil {
		return err
	}
	if c == nil {
		return httpx.Refuse(http.StatusNotFound, "Course not found: "+slug)
	}

	// The 404-vs-403 line (design §12): undiscoverable + hidden is the
	// same 404 as an unknown slug; undiscoverable but LISTED still 403s,
	// because listing already made its existence public.
	if !isDiscoverable(actor, c.OwnerID, c.Visibility) {
		if c.Visibility == "hidden" {
			return httpx.Refuse(http.StatusNotFound, "Course not found: "+slug)
		}
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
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

	// Enrolment is a fact about the caller: only 'active' counts; the nil
	// uuid of an anonymous actor matches no row.
	var enrolled bool
	if err := pool.QueryRow(r.Context(), `
      select exists(
         select 1 from enrollments where user_id = $1 and course_id = $2 and status = 'active'
       ) as exists`, actor.ID, c.ID).Scan(&enrolled); err != nil {
		return err
	}

	httpx.WriteJSON(w, http.StatusOK, courseDetail{
		Slug: c.Slug, Title: c.Title, Subtitle: c.Subtitle, Description: c.Description,
		Tags: tagsOrEmpty(c.Tags), Tracks: tracks, Modules: modules, Visibility: c.Visibility,
		Enrolled: enrolled,
		// The server decides who may see the publish control (Task E).
		CanPublish: policy.Can(actor, "course:visibility:set", ownershipContext(c.OwnerID)),
	})
	return nil
}

func tagsOrEmpty(tags []string) []string {
	if tags == nil {
		return []string{} // a NULL text[] reads as null in Node; the column is
	} // NOT NULL DEFAULT '{}' — this only guards pgx's empty scan
	return tags
}

// ── GET /api/v1/courses/{courseSlug}/manage ─────────────────────────────

type manageDetail struct {
	Slug        string  `json:"slug"`
	Title       string  `json:"title"`
	Subtitle    *string `json:"subtitle"`
	Description *string `json:"description"`
	OwnerID     *string `json:"ownerId"`
	Visibility  string  `json:"visibility"`
}

func manageDetailHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	slug := httpx.Param(r, "courseSlug")

	c, err := loadCourse(r.Context(), pool, slug)
	if err != nil {
		return err
	}
	if c == nil {
		return httpx.Refuse(http.StatusNotFound, "Course not found: "+slug)
	}

	// The settings screen: reachable through no door but course:manage:read,
	// so a denial here is ALWAYS 404 — hidden course or not.
	if !policy.Can(actor, "course:manage:read", ownershipContext(c.OwnerID)) {
		return httpx.Refuse(http.StatusNotFound, "Course not found: "+slug)
	}

	httpx.WriteJSON(w, http.StatusOK, manageDetail{
		Slug: c.Slug, Title: c.Title, Subtitle: c.Subtitle, Description: c.Description,
		OwnerID: c.OwnerID, Visibility: c.Visibility,
	})
	return nil
}

// ── PATCH /api/v1/courses/{courseSlug} ──────────────────────────────────

var knownVisibilities = map[string]bool{"open": true, "restricted": true, "hidden": true}

type patchResult struct {
	Slug       string  `json:"slug"`
	Visibility string  `json:"visibility"`
	OwnerID    *string `json:"ownerId"`
}

// auditMeta is JSON.stringify({ from, to, courseId }) — key order matters for
// any byte-level diff against Node responses.
type auditMeta struct {
	From     any    `json:"from"`
	To       any    `json:"to"`
	CourseID string `json:"courseId"`
}

func patchCourseHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	slug := httpx.Param(r, "courseSlug")

	// Design §13: privileged mutations re-check the database — a role
	// revoked a minute ago must not still be able to publish on a
	// still-valid access token.
	actor, err := auth.ActorWithFreshRoles(r.Context(), pool, auth.ResolveActor(r, pool))
	if err != nil {
		return err
	}
	c, err := loadCourse(r.Context(), pool, slug)
	if err != nil {
		return err
	}
	if c == nil || (c.Visibility == "hidden" && !isDiscoverable(actor, c.OwnerID, c.Visibility)) {
		return httpx.Refuse(http.StatusNotFound, "Course not found: "+slug)
	}

	body := bodyFields(httpx.BodyOf(r)) // request.body ?? {}
	rawVis, hasVisibility := body["visibility"]
	rawOwner, hasOwnerId := body["ownerId"]
	if !hasVisibility && !hasOwnerId {
		return httpx.Refuse(http.StatusBadRequest, "Provide at least one of: visibility, ownerId.")
	}

	next := patchResult{Slug: c.Slug, Visibility: c.Visibility, OwnerID: c.OwnerID}
	if hasVisibility {
		if next.Visibility, err = nextVisibility(actor, c.OwnerID, rawVis); err != nil {
			return err
		}
	}
	if hasOwnerId {
		if next.OwnerID, err = nextOwner(r.Context(), pool, actor, c.OwnerID, rawOwner); err != nil {
			return err
		}
	}

	// One statement, both columns, always: the unprovided one is rewritten
	// with its current value.
	if _, err := pool.Exec(r.Context(),
		"update courses set visibility = $2, owner_id = $3, updated_at = now() where id = $1",
		c.ID, next.Visibility, next.OwnerID); err != nil {
		return err
	}

	// Design §12: publishing and transferring are two different acts and
	// get two audit entries; each fires only on an actual change.
	if next.Visibility != c.Visibility {
		if err := insertAudit(r.Context(), pool, actor.ID, "course.visibility_set", c.Slug,
			auditMeta{From: c.Visibility, To: next.Visibility, CourseID: c.ID}); err != nil {
			return err
		}
	}
	if !sameOwner(next.OwnerID, c.OwnerID) {
		if err := insertAudit(r.Context(), pool, actor.ID, "course.ownership_transferred", c.Slug,
			auditMeta{From: c.OwnerID, To: next.OwnerID, CourseID: c.ID}); err != nil {
			return err
		}
	}
	httpx.WriteJSON(w, http.StatusOK, next)
	return nil
}

// nextVisibility and nextOwner check one PATCH field each, against can() with
// the CURRENT ownership — the whole reason course:visibility:set exists.
func nextVisibility(actor policy.Actor, ownerID *string, raw any) (string, error) {
	v, _ := raw.(string)
	if !knownVisibilities[v] {
		return "", httpx.Refuse(http.StatusBadRequest, "visibility must be one of: open, restricted, hidden.")
	}
	if !policy.Can(actor, "course:visibility:set", ownershipContext(ownerID)) {
		return "", httpx.Refuse(http.StatusForbidden, "Forbidden")
	}
	return v, nil
}

func nextOwner(ctx context.Context, pool *db.Pool, actor policy.Actor, ownerID *string, raw any) (*string, error) {
	target, isString := raw.(string)
	if !isString { // null included: ownership is never cleared here
		return nil, httpx.Refuse(http.StatusBadRequest, "ownerId must be a string user id.")
	}
	if !policy.Can(actor, "course:ownership:transfer", ownershipContext(ownerID)) {
		return nil, httpx.Refuse(http.StatusForbidden, "Forbidden")
	}
	var one int
	err := pool.QueryRow(ctx, "select 1 from users where id = $1", target).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.Refuse(http.StatusBadRequest, "No such user: "+target)
	}
	return &target, err // a malformed uuid 500s here exactly like node-pg's does
}

func sameOwner(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func insertAudit(ctx context.Context, pool *db.Pool, actorID, action, target string, meta auditMeta) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err // struct of strings — unreachable
	}
	_, err = pool.Exec(ctx,
		`insert into audit_log (actor_id, action, target, meta)
         values ($1, $2, $3, $4::jsonb)`, actorID, action, target, string(raw))
	return err
}

func bodyFields(b httpx.Body) map[string]any {
	if m, ok := b.Value.(map[string]any); ok {
		return m
	}
	return map[string]any{} // a non-object JSON body behaves as no fields (Node: typeof guard upstream)
}

// ── POST/DELETE /api/v1/courses/{courseSlug}/enrolments ─────────────────

type enrolResult struct {
	Enrolled   bool      `json:"enrolled"`
	EnrolledAt time.Time `json:"enrolledAt"`
}

func enrolHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	slug := httpx.Param(r, "courseSlug")

	f, err := loadCourseFacts(r.Context(), pool, slug)
	if err != nil {
		return err
	}
	if f == nil {
		return httpx.Refuse(http.StatusNotFound, "Course not found: "+slug)
	}
	if f.Visibility == "hidden" && !isDiscoverable(actor, f.OwnerID, f.Visibility) {
		return httpx.Refuse(http.StatusNotFound, "Course not found: "+slug)
	}

	// course:enrol's STUDENT_ENROLLABLE predicate IS the visibility gate;
	// an admin has no cell here at all (§5.1).
	if !policy.Can(actor, "course:enrol", policyContext(f.OwnerID, f.Visibility)) {
		if f.Visibility == "restricted" {
			return httpx.Refuse(http.StatusForbidden, "This course requires an invite to join.")
		}
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}

	var enrolledAt time.Time
	err = pool.QueryRow(r.Context(), `
      insert into enrollments (user_id, course_id, status)
      values ($1, $2, 'active')
      on conflict (user_id, course_id) do update set status = 'active', updated_at = now()
      returning enrolled_at`, actor.ID, f.ID).Scan(&enrolledAt)
	if err != nil {
		return err
	}

	httpx.WriteJSON(w, http.StatusOK, enrolResult{Enrolled: true, EnrolledAt: enrolledAt})
	return nil
}

type unenrolResult struct {
	Enrolled bool `json:"enrolled"`
}

func unenrolHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	slug := httpx.Param(r, "courseSlug")

	f, err := loadCourseFacts(r.Context(), pool, slug)
	if err != nil {
		return err
	}
	if f == nil {
		return httpx.Refuse(http.StatusNotFound, "Course not found: "+slug)
	}
	if f.Visibility == "hidden" && !isDiscoverable(actor, f.OwnerID, f.Visibility) {
		return httpx.Refuse(http.StatusNotFound, "Course not found: "+slug)
	}

	// course:leave — deliberately NOT course:enrol: joining is gated by
	// visibility, leaving never is. Membership itself is the UPDATE below
	// (a withdrawn or missing row withdraws nothing and still answers 200).
	if !policy.Can(actor, "course:leave", policyContext(f.OwnerID, f.Visibility)) {
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}

	// Soft delete: the enrollment FACT survives as 'withdrawn'; POST flips
	// it back to 'active' on the same row (keeping enrolled_at).
	if _, err := pool.Exec(r.Context(), `
      update enrollments set status = 'withdrawn', updated_at = now()
       where user_id = $1 and course_id = $2 and status = 'active'`, actor.ID, f.ID); err != nil {
		return err
	}

	httpx.WriteJSON(w, http.StatusOK, unenrolResult{Enrolled: false})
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

	f, err := loadCourseFacts(r.Context(), pool, slug)
	if err != nil {
		return err
	}
	if f == nil {
		return httpx.Refuse(http.StatusNotFound, "Course not found: "+slug)
	}
	// Checked BEFORE the lesson lookup: a hidden course's lessons must not
	// be discoverable by slug-guessing.
	if f.Visibility == "hidden" && !isDiscoverable(actor, f.OwnerID, f.Visibility) {
		return httpx.Refuse(http.StatusNotFound, "Course not found: "+slug)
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

	// lesson:read runs AFTER the lookups (courses.ts pins this order): an
	// actor who may not read gets 403 whether or not the lesson existed.
	if !policy.Can(actor, "lesson:read", policyContext(f.OwnerID, f.Visibility)) {
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}

	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}
