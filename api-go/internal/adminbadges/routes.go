// Package adminbadges ports internal/adminbadges — the badge CRUD
// and the YAML export (design §9.3). GET /admin/degrees from that same file
// already lives in internal/adminpeople; when a later pass relocates it, this
// is where it belongs.
//
// THE TWO SOURCES ARE THE WHOLE SHAPE OF THIS MODULE (§9.3): git-sourced
// badges are derived state the next sync rewrites, admin-sourced ones are
// source of truth. A git badge is read-only here (409 on PATCH and DELETE);
// export works on both so an operator can diff the instance against its repo.
// Deleting a badge anybody earned is refused with the award count in the
// message — badges are never revoked, and deleting a definition must not
// become a way to do it. Reads trust the JWT's roles; every privileged WRITE
// re-reads them from the database first (design §13).
package adminbadges

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sxntixgo/gokit/audit"

	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/content"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

const badgeSelect = `
  select b.slug, b.title, b.description, b.source, c.slug as course_slug, b.criteria,
         (select count(*)::int from user_badges ub where ub.badge_id = b.id) as award_count,
         b.created_at, b.updated_at
    from badges b
    left join courses c on c.id = b.course_id`

// Register mounts the badge routes. Same shape as every other package:
// caller builds the router and passes it in. GET /admin/degrees — the fifth
// route of admin-badges.ts — already lives in internal/adminpeople.
func Register(rt *httpx.Router, pool *db.Pool, auditSink audit.Sink) {
	rt.GET("/api/v1/admin/badges", listBadges(pool))
	rt.POST("/api/v1/admin/badges", createBadge(pool))
	rt.PATCH("/api/v1/admin/badges/:badgeSlug", updateBadge(pool))
	rt.DELETE("/api/v1/admin/badges/:badgeSlug", deleteBadge(pool, auditSink))
	rt.GET("/api/v1/admin/badges/:badgeSlug/export", exportBadge(pool))
}

// ---------------------------------------------------------------------------
// shared helpers (package-local by precedent: adminpeople/invites each keep
// their own copy of this transport vocabulary)
// ---------------------------------------------------------------------------

func fail(w http.ResponseWriter, err error) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code != "" {
		httpx.WriteError(w, &httpx.FrameworkError{
			StatusCode: http.StatusInternalServerError,
			Code:       pgErr.Code,
			Error:      "Internal Server Error",
			Message:    pgErr.Message,
		})
		return
	}
	httpx.WriteError(w, httpx.NewFrameworkError(http.StatusInternalServerError, err.Error()))
}

// bodyObject returns the parsed JSON body or an empty object (Node's
// `request.body ?? {}`).
func bodyObject(r *http.Request) map[string]any {
	body := httpx.BodyOf(r)
	if obj, ok := body.Value.(map[string]any); body.Kind == httpx.BodyJSON && ok {
		return obj
	}
	return map[string]any{}
}

// isoMillis formats an instant the way a JS Date serialises in JSON.
func isoMillis(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// plainJSON re-decodes a UseNumber-parsed body value the way JS JSON.parse
// hands it to AJV: every number a float64 (the content validator's instance
// side matches api/'s parsed values). Key order is irrelevant to validation;
// jsonb normalisation erases it on storage anyway.
func plainJSON(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return v
	}
	return out
}

// validationMessage is badRequest()'s one wording: `Prefix: /path message; …`
// — the same join for a 400 write refusal and the export's 422.
func validationMessage(prefix string, errs []content.ValidationError) string {
	return prefix + ": " + strings.Join(joinErrs(errs), "; ")
}

func joinErrs(errs []content.ValidationError) []string {
	parts := make([]string, len(errs))
	for i, e := range errs {
		parts[i] = e.Path + " " + e.Message
	}
	return parts
}

// ---------------------------------------------------------------------------
// the badge row BADGE_SELECT loads and its JSON shape (serializeBadge — field
// order IS the response's key order)
// ---------------------------------------------------------------------------

type badgeJSON struct {
	Slug        string          `json:"slug"`
	Title       string          `json:"title"`
	Description *string         `json:"description"`
	Source      string          `json:"source"`
	CourseSlug  *string         `json:"courseSlug"`
	Criteria    json.RawMessage `json:"criteria"`
	AwardCount  int             `json:"awardCount"`
	CreatedAt   string          `json:"createdAt"`
	UpdatedAt   string          `json:"updatedAt"`
}

func serializeBadge(slug, title, source string, description, courseSlug *string,
	criteria []byte, awardCount int, createdAt, updatedAt time.Time) badgeJSON {
	raw := json.RawMessage(criteria)
	if len(raw) == 0 { // jsonb is NOT NULL; belt-and-belt against an empty scan
		raw = json.RawMessage("null")
	}
	return badgeJSON{
		Slug: slug, Title: title, Description: description, Source: source,
		CourseSlug: courseSlug, Criteria: raw, AwardCount: awardCount,
		CreatedAt: isoMillis(createdAt), UpdatedAt: isoMillis(updatedAt),
	}
}

// scanBadge scans one BADGE_SELECT row.
func scanBadge(scanner interface{ Scan(dest ...any) error }) (badgeJSON, error) {
	var (
		slug, title, source string
		description         *string
		courseSlug          *string
		criteria            []byte
		awardCount          int
		createdAt           time.Time
		updatedAt           time.Time
	)
	if err := scanner.Scan(&slug, &title, &description, &source, &courseSlug,
		&criteria, &awardCount, &createdAt, &updatedAt); err != nil {
		return badgeJSON{}, err
	}
	return serializeBadge(slug, title, source, description, courseSlug, criteria, awardCount, createdAt, updatedAt), nil
}

// selectBadgeOne is `${BADGE_SELECT} where b.slug = $1`; found=false mirrors
// Node's rows[0] === undefined (a DB error is not "not found").
func selectBadgeOne(ctx context.Context, pool *db.Pool, slug string) (badgeJSON, bool, error) {
	row, err := scanBadge(pool.QueryRow(ctx, badgeSelect+` where b.slug = $1`, slug))
	if errors.Is(err, pgx.ErrNoRows) {
		return badgeJSON{}, false, nil
	}
	if err != nil {
		return badgeJSON{}, false, err
	}
	return row, true, nil
}

// courseIDBySlug is `select id from courses where slug = $1` → the first row's
// id or "" (Node's rows[0]?.id ?? null).
func courseIDBySlug(ctx context.Context, pool *db.Pool, slug string) (string, error) {
	var id string
	err := pool.QueryRow(ctx, `select id from courses where slug = $1`, slug).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// ---------------------------------------------------------------------------
// GET /api/v1/admin/badges — the admin's badge table (§9.3)
// ---------------------------------------------------------------------------

func listBadges(pool *db.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, pool)
		if !policy.Can(actor, "badge:list", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		rows, err := pool.Query(r.Context(), badgeSelect+` order by b.title`)
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()

		out := []badgeJSON{} // [], never null
		for rows.Next() {
			badge, err := scanBadge(rows)
			if err != nil {
				fail(w, err)
				return
			}
			out = append(out, badge)
		}
		if err := rows.Err(); err != nil {
			fail(w, err)
			return
		}

		httpx.WriteJSON(w, http.StatusOK, out) // a bare array, as in Node
	}
}

// ---------------------------------------------------------------------------
// POST /api/v1/admin/badges — define an admin badge (§9.3)
// ---------------------------------------------------------------------------

// buildBadgeCandidate is the route's candidate object: the five keys, each
// present only when the body names it (Node's conditional spreads). An
// explicit JSON null stays a null — AJV words that as a type error, not as a
// missing property.
func buildBadgeCandidate(body map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"slug", "title", "description", "course", "criteria"} {
		if v, ok := body[k]; ok {
			out[k] = plainJSON(v)
		}
	}
	return out
}

func createBadge(pool *db.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Design §13: a privileged mutation re-reads its own roles first.
		actor, _ := auth.ActorWithFreshRoles(r.Context(), pool, auth.ResolveActor(r, pool))
		if !policy.Can(actor, "badge:global:define", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		// Validated as a WHOLE badge against the importer's own schema — slug
		// shape, title and the closed criteria vocabulary in one wording.
		candidate := buildBadgeCandidate(bodyObject(r))
		result := content.ValidateBadge(candidate)
		if !result.Valid {
			httpx.WriteMessage(w, http.StatusBadRequest, validationMessage("Invalid badge", result.Errors))
			return
		}

		slug, _ := candidate["slug"].(string)
		title, _ := candidate["title"].(string)
		var description *string
		if d, ok := candidate["description"].(string); ok {
			description = &d
		}

		// §9.3: slugs are globally unique ACROSS BOTH SOURCES, so colliding
		// with a git badge 409s here just as an admin slug is refused there.
		var one int
		err := pool.QueryRow(r.Context(), `select 1 from badges where slug = $1`, slug).Scan(&one)
		if err == nil {
			httpx.WriteMessage(w, http.StatusConflict, `A badge with slug "`+slug+`" already exists.`)
			return
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			fail(w, err)
			return
		}

		// A course scope naming a course this instance has not imported is a
		// 400 here (an admin typo), unlike the importer's cross-repo rule.
		var courseID *string
		if courseSlug, ok := candidate["course"].(string); ok { // validation made it a string
			id, err := courseIDBySlug(r.Context(), pool, courseSlug)
			if err != nil {
				fail(w, err)
				return
			}
			if id == "" {
				httpx.WriteMessage(w, http.StatusBadRequest, `No course with slug "`+courseSlug+`" on this instance.`)
				return
			}
			courseID = &id
		}

		criteriaJSON, err := json.Marshal(candidate["criteria"])
		if err != nil { // parsed JSON re-marshals; belt like every other guard
			fail(w, err)
			return
		}
		var createdSlug string
		err = pool.QueryRow(r.Context(),
			`insert into badges (slug, title, description, source, course_id, criteria, created_by)
       values ($1, $2, $3, 'admin', $4, $5::jsonb, $6)
       returning slug`,
			slug, title, description, courseID, string(criteriaJSON), actor.ID).
			Scan(&createdSlug)
		if err != nil {
			fail(w, err)
			return
		}

		created, found, err := selectBadgeOne(r.Context(), pool, createdSlug)
		if err != nil {
			fail(w, err)
			return
		}
		if !found { // Node's created.rows[0]! 500s on this race; so does this
			fail(w, errors.New("badge disappeared after insert"))
			return
		}
		httpx.WriteJSON(w, http.StatusCreated, created)
	}
}

// ---------------------------------------------------------------------------
// PATCH /api/v1/admin/badges/:badgeSlug — edit an admin badge (§9.3)
// ---------------------------------------------------------------------------

func updateBadge(pool *db.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, _ := auth.ActorWithFreshRoles(r.Context(), pool, auth.ResolveActor(r, pool))
		if !policy.Can(actor, "badge:update", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		badgeSlug := httpx.Param(r, "badgeSlug")
		body := bodyObject(r)

		var (
			id     string
			source string
		)
		err := pool.QueryRow(r.Context(), `select id, source from badges where slug = $1`, badgeSlug).
			Scan(&id, &source)
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteMessage(w, http.StatusNotFound, "Badge not found: "+badgeSlug)
			return
		}
		if err != nil {
			fail(w, err)
			return
		}
		if source == "git" {
			httpx.WriteMessage(w, http.StatusConflict,
				`Badge "`+badgeSlug+`" is git-sourced and read-only here: the next sync of its repo would silently `+
					`undo any edit. Change it in the curriculum repo, or export this badge to YAML and promote the change there.`)
			return
		}

		if raw, ok := body["criteria"]; ok { // only when named — undefined ≠ null here
			result := content.ValidateBadgeCriteria(plainJSON(raw))
			if !result.Valid {
				httpx.WriteMessage(w, http.StatusBadRequest, validationMessage("Invalid criteria", result.Errors))
				return
			}
		}
		if raw, ok := body["title"]; ok {
			s, isStr := raw.(string)
			if !isStr || strings.TrimSpace(s) == "" {
				httpx.WriteMessage(w, http.StatusBadRequest, "title must be a non-empty string.")
				return
			}
		}
		if raw, ok := body["description"]; ok && raw != nil {
			if _, isStr := raw.(string); !isStr {
				httpx.WriteMessage(w, http.StatusBadRequest, "description must be a string or null.")
				return
			}
		}

		// `course: null` unscopes the badge; omitting `course` leaves the scope
		// alone. The two are different requests and must not collapse.
		var courseID *string
		if raw, ok := body["course"]; ok && raw != nil {
			slug, isStr := raw.(string)
			if !isStr {
				httpx.WriteMessage(w, http.StatusBadRequest, "course must be a course slug or null.")
				return
			}
			id, err := courseIDBySlug(r.Context(), pool, slug)
			if err != nil {
				fail(w, err)
				return
			}
			if id == "" {
				httpx.WriteMessage(w, http.StatusBadRequest, `No course with slug "`+slug+`" on this instance.`)
				return
			}
			courseID = &id
		}

		// COALESCE per column, so a partial body edits only what it names.
		// Nothing touches user_badges: editing criteria changes who WILL earn
		// this badge, never who has (§9.3).
		var (
			titleVal *string
			descVal  *string
			critVal  *string
		)
		if raw, ok := body["title"]; ok {
			s, _ := raw.(string) // type-checked above
			titleVal = &s
		}
		descNamed := hasKey(body, "description")
		if descNamed {
			if s, isStr := body["description"].(string); isStr {
				descVal = &s
			}
		}
		courseNamed := hasKey(body, "course")
		if raw, ok := body["criteria"]; ok {
			// Node's JSON.stringify(body.criteria): re-encoding the PARSED value
			// (not the request text) is what normalises 5.0 to 5 on both servers.
			text, err := json.Marshal(plainJSON(raw))
			if err != nil {
				fail(w, err)
				return
			}
			s := string(text)
			critVal = &s
		}

		_, err = pool.Exec(r.Context(),
			`update badges
              set title = coalesce($2, title),
                  description = case when $3::boolean then $4 else description end,
                  course_id = case when $5::boolean then $6 else course_id end,
                  criteria = coalesce($7::jsonb, criteria),
                  updated_at = now()
            where id = $1`,
			id, titleVal, descNamed, descVal, courseNamed, courseID, critVal)
		if err != nil {
			fail(w, err)
			return
		}

		updated, found, err := selectBadgeOne(r.Context(), pool, badgeSlug)
		if err != nil {
			fail(w, err)
			return
		}
		if !found { // Node's updated.rows[0]! crashes on this race; so does this
			fail(w, errors.New("badge disappeared during update"))
			return
		}
		httpx.WriteJSON(w, http.StatusOK, updated)
	}
}

func hasKey(m map[string]any, k string) bool {
	_, ok := m[k]
	return ok
}

// ---------------------------------------------------------------------------
// DELETE /api/v1/admin/badges/:badgeSlug — refuse what is earned (§9.3)
// ---------------------------------------------------------------------------

func deleteBadge(pool *db.Pool, sink audit.Sink) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, _ := auth.ActorWithFreshRoles(r.Context(), pool, auth.ResolveActor(r, pool))
		if !policy.Can(actor, "badge:delete", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		badgeSlug := httpx.Param(r, "badgeSlug")
		var (
			id         string
			source     string
			awardCount int
		)
		err := pool.QueryRow(r.Context(),
			`select b.id, b.source,
              (select count(*)::int from user_badges ub where ub.badge_id = b.id) as award_count
         from badges b where b.slug = $1`, badgeSlug).
			Scan(&id, &source, &awardCount)
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteMessage(w, http.StatusNotFound, "Badge not found: "+badgeSlug)
			return
		}
		if err != nil {
			fail(w, err)
			return
		}
		if source == "git" {
			httpx.WriteMessage(w, http.StatusConflict,
				`Badge "`+badgeSlug+`" is git-sourced: remove it from the curriculum repo and re-sync instead.`)
			return
		}
		if awardCount > 0 {
			noun := "people"
			if awardCount == 1 {
				noun = "person"
			}
			httpx.WriteMessage(w, http.StatusConflict,
				`Badge "`+badgeSlug+`" has been earned by `+strconv.Itoa(awardCount)+` `+noun+
					` and cannot be deleted — deleting a definition would revoke every award of it, and badges are never revoked (design §9.3).`)
			return
		}

		if _, err := pool.Exec(r.Context(), `delete from badges where id = $1`, id); err != nil {
			fail(w, err)
			return
		}
		audit.Activity(r.Context(), sink, audit.Event{
			Type:   audit.ActivityType,
			Action: "badge.delete",
			UserID: actor.ID,
			Target: "badge:" + badgeSlug,
		})
		w.WriteHeader(http.StatusNoContent) // reply.code(204).send(): no body
	}
}

// ---------------------------------------------------------------------------
// GET /api/v1/admin/badges/:badgeSlug/export — the git bridge (§9.3)
// ---------------------------------------------------------------------------

func exportBadge(pool *db.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor := auth.ResolveActor(r, pool) // a read: the JWT's roles are enough
		if !policy.Can(actor, "badge:export", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}

		badgeSlug := httpx.Param(r, "badgeSlug")
		row, found, err := selectBadgeOne(r.Context(), pool, badgeSlug)
		if err != nil {
			fail(w, err)
			return
		}
		if !found {
			httpx.WriteMessage(w, http.StatusNotFound, "Badge not found: "+badgeSlug)
			return
		}

		exported := badgeToYAML(row)
		if exported.error != "" {
			httpx.WriteMessage(w, http.StatusUnprocessableEntity, exported.error)
			return
		}
		w.Header().Set("Content-Type", "application/yaml") // reply.type('application/yaml')
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(exported.yaml))
	}
}

type exportResult struct {
	yaml  string
	error string
}

// badgeToYAML is the route's badgeToYaml: a course.yaml `badges:` list item in
// the schema's reading order, validated before it goes out — an export that
// does not validate would fail on re-import of the repo it was pasted into.
func badgeToYAML(row badgeJSON) exportResult {
	validate := map[string]any{"slug": row.Slug, "title": row.Title}
	if row.Description != nil {
		validate["description"] = *row.Description
	}
	if row.CourseSlug != nil {
		validate["course"] = *row.CourseSlug
	}
	var criteriaVal any
	if err := json.Unmarshal(row.Criteria, &criteriaVal); err != nil {
		return exportResult{error: "Badge \"" + row.Slug +
			"\" does not validate against schemas/badge.schema.json and cannot be exported: /criteria invalid JSON"}
	}
	validate["criteria"] = criteriaVal

	if result := content.ValidateBadge(validate); !result.Valid {
		return exportResult{error: "Badge \"" + row.Slug +
			"\" does not validate against schemas/badge.schema.json and cannot be exported: " +
			strings.Join(joinErrs(result.Errors), "; ")}
	}

	criteriaYAML, err := parseOrdered(row.Criteria) // key order straight from the jsonb text
	if err != nil {
		return exportResult{error: "Badge \"" + row.Slug + "\" cannot be exported: criteria is not valid JSON"}
	}

	item := yobj{{key: "slug", val: row.Slug}, {key: "title", val: row.Title}}
	if row.Description != nil {
		item = append(item, ykvp{key: "description", val: *row.Description})
	}
	if row.CourseSlug != nil {
		item = append(item, ykvp{key: "course", val: *row.CourseSlug})
	}
	item = append(item, ykvp{key: "criteria", val: criteriaYAML})

	return exportResult{yaml: indentFragment(emitYAML([]any{item}))}
}
