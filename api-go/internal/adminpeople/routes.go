// Package adminpeople serves what an admin reads about the instance: the audit
// log and the degrees every repository declared. Accounts are in internal/auth.
package adminpeople

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
	"github.com/sxntixgo/learn/api-go/internal/progression"
)

const (
	defaultLimit = 50
	maxLimit     = 200
)

// Register mounts the audit and degree routes.
func Register(rt *httpx.Router, pool *db.Pool) {
	rt.GET("/api/v1/admin/audit", httpx.Handle(pool, listAudit))
	rt.GET("/api/v1/admin/degrees", httpx.Handle(pool, listDegrees))
}

// ---------------------------------------------------------------------------
// shared helpers
// ---------------------------------------------------------------------------

// numberFromString is JS Number(str) for a query parameter: trim, empty is 0,
// a full parse otherwise, NaN for anything else. "Infinity"/"1e999" come back
// as ±Inf exactly like JS does; every caller tests finiteness itself.
func numberFromString(s string) float64 {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return 0
	}
	n, err := strconv.ParseFloat(trimmed, 64)
	if errors.Is(err, strconv.ErrSyntax) {
		return math.NaN()
	}
	return n // ErrRange still hands back the ±Inf JS would produce
}

// clampLimit is admin-people.ts's clampLimit: an absent parameter (or anything
// Number() turns into NaN or Infinity — including "Infinity") means 50, the
// rest floors into [1, 200]. Note "?limit=": Number("") is 0 and clamps UP to
// 1, NOT back to the default. Go's Query() cannot tell "" from absent, hence
// the present flag (Query().Has).
func clampLimit(raw string, present bool) int {
	if !present {
		return defaultLimit
	}
	n := numberFromString(raw)
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return defaultLimit
	}
	floor := math.Floor(n)
	if floor < 1 {
		return 1
	}
	if floor > maxLimit {
		return maxLimit
	}
	return int(floor)
}

// isoMillis formats an instant the way a JS Date serialises in JSON: always
// UTC, always exactly three fractional digits.
func isoMillis(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// ---------------------------------------------------------------------------
// GET /api/v1/admin/audit — newest first (§12: every privileged action)
// ---------------------------------------------------------------------------

type auditEntryJSON struct {
	ID          string          `json:"id"` // uuid, like every id here — a JSON string under Node too
	Action      string          `json:"action"`
	ActorID     *string         `json:"actorId"`
	ActorHandle *string         `json:"actorHandle"`
	Target      *string         `json:"target"`
	Meta        json.RawMessage `json:"meta"`
	OccurredAt  string          `json:"occurredAt"`
}

func listAudit(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	if !policy.Can(actor, "audit:read", policy.Resource{}) {
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}

	// Empty is "no filter" in Node (`typeof === 'string' && !== ''`); Go's
	// Get returns "" for absent too, and both become a NULL parameter.
	var action *string
	if raw := r.URL.Query().Get("action"); raw != "" {
		action = &raw
	}

	rows, err := pool.Query(r.Context(),
		`select a.id, a.action, a.actor_id, a.target, a.meta, a.occurred_at, u.handle as actor_handle
           from audit_log a
           left join users u on u.id = a.actor_id
          where ($2::text is null or a.action = $2::text)
          order by a.occurred_at desc, a.id desc
          limit $1`,
		clampLimit(r.URL.Query().Get("limit"), r.URL.Query().Has("limit")), action)
	if err != nil {
		return err
	}
	defer rows.Close()

	out := []auditEntryJSON{} // [], never null
	for rows.Next() {
		var (
			entry      auditEntryJSON
			meta       json.RawMessage
			occurredAt time.Time
		)
		if err := rows.Scan(&entry.ID, &entry.Action, &entry.ActorID, &entry.Target,
			&meta, &occurredAt, &entry.ActorHandle); err != nil {
			return err
		}
		// meta is jsonb (not null): passing the stored bytes out untouched
		// is byte-identical to what Node parses and re-stringifies.
		if len(meta) == 0 {
			meta = json.RawMessage("{}")
		}
		entry.Meta = meta
		entry.OccurredAt = isoMillis(occurredAt)
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	httpx.WriteJSON(w, http.StatusOK, out) // a bare array, as in Node
	return nil
}

// ---------------------------------------------------------------------------
// GET /api/v1/admin/degrees — the admin's satisfiability view (§6.1)
// ---------------------------------------------------------------------------

type degreeElectivesJSON struct {
	Choose int      `json:"choose"`
	From   []string `json:"from"`
}

type degreeAdminJSON struct {
	Slug           string               `json:"slug"`
	Title          string               `json:"title"`
	Description    *string              `json:"description"`
	RepoURL        *string              `json:"repoUrl"`
	Required       []string             `json:"required"`
	Electives      *degreeElectivesJSON `json:"electives"`
	Satisfiable    bool                 `json:"satisfiable"`
	MissingCourses []string             `json:"missingCourses"`
	AwardCount     int                  `json:"awardCount"`
}

func listDegrees(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	if !policy.Can(actor, "degree:list", policy.Resource{}) {
		return httpx.Refuse(http.StatusForbidden, "Forbidden")
	}

	rows, err := pool.Query(r.Context(),
		`select d.slug, d.title, d.description, r.url as repo_url,
              d.required_slugs, d.electives_choose, d.electives_from,
              (select count(*)::int from user_degrees ud where ud.degree_id = d.id) as award_count
           from degrees d
           left join content_repos r on r.id = d.repo_id
          order by d.title`)
	if err != nil {
		return err
	}
	defer rows.Close()

	// The instance's whole imported catalogue: satisfiability is about the
	// degrees and what THIS instance has, not about any one learner.
	imported := map[string]string{}
	courses, err := pool.Query(r.Context(), `select slug, title from courses`)
	if err != nil {
		return err
	}
	for courses.Next() {
		var slug, title string
		if err := courses.Scan(&slug, &title); err != nil {
			courses.Close()
			return err
		}
		imported[slug] = title
	}
	coursesErr := courses.Err()
	courses.Close()
	if coursesErr != nil {
		return coursesErr
	}

	out := []degreeAdminJSON{} // [], never null
	for rows.Next() {
		var (
			slug, title   string
			description   *string
			repoURL       *string
			required      []string
			electivesFrom []string
			choose        int
			awardCount    int
		)
		if err := rows.Scan(&slug, &title, &description, &repoURL,
			&required, &choose, &electivesFrom, &awardCount); err != nil {
			return err
		}

		definition := progression.DegreeDefinition{
			Slug: slug, Title: title, Description: description,
			RequiredSlugs: required, ElectivesChoose: choose, ElectivesFrom: electivesFrom,
		}
		// An EMPTY completed set — computeDegreeProgress is asked only for
		// satisfiable/missingCourses here (design §6.1's admin screen).
		view := progression.ComputeDegreeProgress(definition, progression.DegreeContext{
			ImportedCourses: imported,
		})

		if required == nil {
			required = []string{}
		}
		electives := (*degreeElectivesJSON)(nil)
		if choose > 0 || len(electivesFrom) > 0 {
			from := electivesFrom
			if from == nil {
				from = []string{}
			}
			electives = &degreeElectivesJSON{Choose: choose, From: from}
		}

		out = append(out, degreeAdminJSON{
			Slug: slug, Title: title, Description: description, RepoURL: repoURL,
			Required: required, Electives: electives,
			Satisfiable: view.Satisfiable, MissingCourses: view.MissingCourses, AwardCount: awardCount,
		})
	}
	if err := rows.Err(); err != nil {
		return err
	}

	httpx.WriteJSON(w, http.StatusOK, out) // a bare array, as in Node
	return nil
}
