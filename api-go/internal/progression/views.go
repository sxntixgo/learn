package progression

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/sxntixgo/learn/api-go/internal/access"
	"github.com/sxntixgo/learn/api-go/internal/db"
)

// The read side: what /api/v1/me/badges and /api/v1/me/degrees return —
// views.ts. Locked badges ship alongside earned ones (design §9.3), each with
// the same scalar progress pair the evaluator used to decide it. `earned`
// comes ONLY from user_badges / user_degrees, never recomputed: an award is a
// fact about a moment, so earned:true can legitimately sit under a progress
// bar that has since dropped below target.

// CriterionProgress is the OpenAPI `CriterionProgress` — Evaluation minus
// `satisfied`, which views.ts drops on purpose: it answers "would this be
// awarded now", not what a learner is shown.
type CriterionProgress struct {
	Current float64 `json:"current"`
	Target  float64 `json:"target"`
	Percent int     `json:"percent"`
	Unit    string  `json:"unit"`
}

// BadgeView mirrors the OpenAPI `BadgeProgress`. Criteria echoes the stored
// jsonb verbatim (the row parsed — it just isn't reformatted).
type BadgeView struct {
	Slug        string            `json:"slug"`
	Title       string            `json:"title"`
	Description *string           `json:"description"`
	CourseSlug  *string           `json:"courseSlug"`
	Criteria    json.RawMessage   `json:"criteria"`
	Earned      bool              `json:"earned"`
	AwardedAt   any               `json:"awardedAt"` // string | null
	Progress    CriterionProgress `json:"progress"`
}

var qBadgeViewRows = `select b.slug, b.title, b.description, c.slug as course_slug, b.criteria, ub.awarded_at
   from badges b
   left join courses c on c.id = b.course_id
   left join user_badges ub on ub.badge_id = b.id and ub.user_id = $1
  where ub.awarded_at is not null or (` + access.AvailableBadge("b") + `)
  order by b.title`

// ListBadgeProgress is views.ts's listBadgeProgress. A badge whose criteria
// cannot be parsed is OMITTED rather than rendered with a nonsense progress
// bar — showing an unearnable goal is worse than not showing it.
func ListBadgeProgress(ctx context.Context, q db.Querier, userId string) ([]BadgeView, error) {
	rows, err := q.Query(ctx, qBadgeViewRows, userId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type parsedRow struct {
		slug        string
		title       string
		description *string
		courseSlug  *string
		criteria    json.RawMessage
		awardedAt   *time.Time
		criterion   *Criterion
	}
	var parsed []parsedRow
	for rows.Next() {
		var (
			slug, title string
			description *string
			courseSlug  *string
			criteria    []byte
			awardedAt   *time.Time
		)
		if err := rows.Scan(&slug, &title, &description, &courseSlug, &criteria, &awardedAt); err != nil {
			return nil, err
		}
		var value any
		if json.Unmarshal(criteria, &value) != nil {
			continue
		}
		criterion := ParseCriterion(value)
		if criterion == nil {
			continue // omitted, not rendered with a nonsense bar
		}
		parsed = append(parsed, parsedRow{slug, title, description, courseSlug, criteria, awardedAt, criterion})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	views := []BadgeView{}
	if len(parsed) == 0 {
		return views, nil
	}

	criteria := make([]*Criterion, len(parsed))
	for i, p := range parsed {
		criteria[i] = p.criterion
	}
	facts, err := LoadFacts(ctx, q, userId, FactsNeededFor(criteria))
	if err != nil {
		return nil, err
	}

	for _, p := range parsed {
		e := EvaluateCriterion(p.criterion, facts)
		v := BadgeView{
			Slug: p.slug, Title: p.title, Description: p.description, CourseSlug: p.courseSlug,
			Criteria: p.criteria, Earned: p.awardedAt != nil, AwardedAt: awardedAtJSON(isoPtr(p.awardedAt)),
			Progress: CriterionProgress{e.Current, e.Target, e.Percent, e.Unit},
		}
		views = append(views, v)
	}

	// Earned first (most recent award first), then locked by how close they
	// are — the order the dashboard renders in. Stable, matching JS's
	// Array.sort; plain byte-compare stands in for localeCompare, whose
	// differences show up only on non-ASCII titles.
	sort.SliceStable(views, func(i, j int) bool {
		a, b := views[i], views[j]
		if a.Earned != b.Earned {
			return a.Earned
		}
		if a.Earned && b.Earned {
			return isoOf(a.AwardedAt) > isoOf(b.AwardedAt) // '' when null, as (x ?? '') is in JS
		}
		if a.Progress.Percent != b.Progress.Percent {
			return a.Progress.Percent > b.Progress.Percent
		}
		return a.Title < b.Title
	})
	return views, nil
}

func isoOf(v any) string {
	s, _ := v.(string)
	return s
}

var qDegreeViewRows = `select d.slug, d.title, d.description, d.required_slugs, d.electives_choose, d.electives_from,
        ud.awarded_at
   from degrees d
   left join user_degrees ud on ud.degree_id = d.id and ud.user_id = $1
  where ud.awarded_at is not null or ` + access.Available("d") + `
  order by d.title`

// ListDegreeProgress is views.ts's listDegreeProgress.
func ListDegreeProgress(ctx context.Context, q db.Querier, userId string) ([]DegreeProgressView, error) {
	rows, err := q.Query(ctx, qDegreeViewRows, userId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type degreeRow struct {
		def       DegreeDefinition
		awardedAt *time.Time
	}
	var defs []degreeRow
	for rows.Next() {
		var (
			d         DegreeDefinition
			awardedAt *time.Time
		)
		if err := rows.Scan(&d.Slug, &d.Title, &d.Description, &d.RequiredSlugs, &d.ElectivesChoose, &d.ElectivesFrom, &awardedAt); err != nil {
			return nil, err
		}
		defs = append(defs, degreeRow{d, awardedAt})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	views := []DegreeProgressView{}
	if len(defs) == 0 {
		return views, nil
	}

	facts, err := LoadFacts(ctx, q, userId, map[FactKey]bool{FactCourseProgress: true})
	if err != nil {
		return nil, err
	}
	completed := CompletedCoursesOf(facts)

	imported := map[string]string{}
	irows, err := q.Query(ctx, `select c.slug, c.title from readable_courses rc join courses c on c.id = rc.course_id where rc.user_id = $1`, userId)
	if err != nil {
		return nil, err
	}
	defer irows.Close()
	for irows.Next() {
		var slug, title string
		if err := irows.Scan(&slug, &title); err != nil {
			return nil, err
		}
		imported[slug] = title
	}
	if err := irows.Err(); err != nil {
		return nil, err
	}

	for _, row := range defs {
		ctxd := DegreeContext{
			ImportedCourses:  imported,
			CompletedCourses: completed,
			AwardedAt:        isoPtr(row.awardedAt),
		}
		views = append(views, ComputeDegreeProgress(row.def, ctxd))
	}
	return views, nil
}
