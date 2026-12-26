package progression

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/sxntixgo/learn/api-go/internal/access"
	"github.com/sxntixgo/learn/api-go/internal/db"
)

// Awarding (design §9.3) — award.ts. The only writer of user_badges /
// user_degrees, and it runs INSIDE the caller's open transaction on the
// caller's Querier: facts are read after the progress write so the badge
// fires the moment you finish, and an award can never exist for a lesson that
// was never recorded. The concurrency guarantee is the single upsert —
// `on conflict do nothing returning awarded_at` — not the `not exists` filter
// in the candidate queries, which is only an optimisation allowed to be wrong
// under a race. Exactly one racing statement returns a row: that one emits the
// activity event and reports the award, so the animation fires once.

// Award mirrors the OpenAPI `AwardedBadge`.
type Award struct {
	Slug        string  `json:"slug"`
	Title       string  `json:"title"`
	Description *string `json:"description"`
	AwardedAt   string  `json:"awardedAt"`
}

// Notice is the OpenAPI `AwardNotice`: what THIS request earned, never what
// the actor already held. Empty arrays serialize as [] — a client animates a
// non-empty array without tracking what it has shown.
type Notice struct {
	Badges  []Award `json:"badges"`
	Degrees []Award `json:"degrees"`
}

// NoAwards is the notice for a write that could not have earned anything.
func NoAwards() Notice {
	return Notice{Badges: []Award{}, Degrees: []Award{}}
}

type candidateBadge struct {
	id          string
	slug        string
	title       string
	description *string
	criterion   *Criterion
}

// loadCandidateBadges: not already held, with a criterion this event could
// have moved. An unparseable criteria row is DROPPED, never thrown — one
// malformed row must not become a 500 on every lesson anybody completes.
func loadCandidateBadges(ctx context.Context, q db.Querier, userId string, trigger Trigger) ([]candidateBadge, error) {
	rows, err := q.Query(ctx, `select b.id, b.slug, b.title, b.description, b.criteria
	   from badges b
	  where not exists (
	        select 1 from user_badges ub where ub.badge_id = b.id and ub.user_id = $1
	      ) and `+access.AvailableBadge("b"), userId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []candidateBadge
	for rows.Next() {
		var (
			id, slug, title string
			description     *string
			criteria        []byte
		)
		if err := rows.Scan(&id, &slug, &title, &description, &criteria); err != nil {
			return nil, err
		}
		var value any
		if err := json.Unmarshal(criteria, &value); err != nil {
			continue // malformed jsonb: never satisfied, like parseCriterion(null)
		}
		criterion := ParseCriterion(value)
		if criterion == nil || !TriggerAffects(trigger, criterion.Type) {
			continue
		}
		out = append(out, candidateBadge{id: id, slug: slug, title: title, description: description, criterion: criterion})
	}
	return out, rows.Err()
}

// awardRow inserts one award; the returned time is nil when somebody got
// there first (the conflict swallowed the insert).
func awardRow(ctx context.Context, q db.Querier, table, column, userId, id, eventType string, aw awarded) (*time.Time, error) {
	var awardedAt time.Time
	meta, err := json.Marshal(map[string]string{"slug": aw.slug, "title": aw.title})
	if err != nil {
		return nil, err
	}
	err = q.QueryRow(ctx, `insert into `+table+` (user_id, `+column+`) values ($1, $2)
	    on conflict (user_id, `+column+`) do nothing
	    returning awarded_at`, userId, id).Scan(&awardedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil // the race was lost: already awarded by another writer
		}
		return nil, err
	}

	// Only the winner appends the activity event — the feed says once.
	if _, err := q.Exec(ctx, `insert into activity_events (user_id, type, `+column+`, meta)
	    values ($1, '`+eventType+`', $2, $3::jsonb)`, userId, id, string(meta)); err != nil {
		return nil, err
	}
	return &awardedAt, nil
}

type awarded struct{ slug, title string }

// isoZ is JS's toISOString(): UTC, milliseconds, Z — the shape every
// awardedAt in this API has.
func isoZ(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func isoPtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := isoZ(*t)
	return &s
}

// EvaluateAndAward evaluates and awards everything `trigger` could have
// earned `userId`, inside the caller's transaction.
//
// DEGREES FIRST, BADGES SECOND — load-bearing: a degree_earned badge reads
// user_degrees, so a degree finished by this very write must be in the table
// before badge facts load (two fact loads follow from this).
func EvaluateAndAward(ctx context.Context, q db.Querier, userId string, trigger Trigger) (Notice, error) {
	notice := NoAwards()

	// Degrees are gated on the same vocabulary as badges: degree_earned is in
	// a trigger's row exactly when that event could finish a course.
	if TriggerAffects(trigger, TypeDegreeEarned) {
		candidates, err := loadCandidateDegrees(ctx, q, userId)
		if err != nil {
			return notice, err
		}
		if len(candidates) > 0 {
			facts, err := LoadFacts(ctx, q, userId, map[FactKey]bool{FactCourseProgress: true})
			if err != nil {
				return notice, err
			}
			completed := CompletedCoursesOf(facts)
			for _, deg := range candidates {
				if !DegreeSatisfied(deg.def, completed) {
					continue
				}
				at, err := awardRow(ctx, q, "user_degrees", "degree_id", userId, deg.id, "degree_earned",
					awarded{deg.def.Slug, deg.def.Title})
				if err != nil {
					return notice, err
				}
				if at == nil {
					continue
				}
				notice.Degrees = append(notice.Degrees, Award{
					Slug: deg.def.Slug, Title: deg.def.Title, Description: deg.def.Description, AwardedAt: isoZ(*at),
				})
			}
		}
	}

	badges, err := loadCandidateBadges(ctx, q, userId, trigger)
	if err != nil {
		return notice, err
	}
	if len(badges) == 0 {
		return notice, nil
	}

	criteria := make([]*Criterion, len(badges))
	for i, b := range badges {
		criteria[i] = b.criterion
	}
	facts, err := LoadFacts(ctx, q, userId, FactsNeededFor(criteria))
	if err != nil {
		return notice, err
	}

	for _, b := range badges {
		if !EvaluateCriterion(b.criterion, facts).Satisfied {
			continue
		}
		at, err := awardRow(ctx, q, "user_badges", "badge_id", userId, b.id, "badge_awarded",
			awarded{b.slug, b.title})
		if err != nil {
			return notice, err
		}
		if at == nil {
			continue
		}
		notice.Badges = append(notice.Badges, Award{Slug: b.slug, Title: b.title, Description: b.description, AwardedAt: isoZ(*at)})
	}
	return notice, nil
}

type candidateDegree struct {
	id  string
	def DegreeDefinition
}

func loadCandidateDegrees(ctx context.Context, q db.Querier, userId string) ([]candidateDegree, error) {
	rows, err := q.Query(ctx, `select d.id, d.slug, d.title, d.description, d.required_slugs, d.electives_choose, d.electives_from
	   from degrees d
	  where not exists (
	        select 1 from user_degrees ud where ud.degree_id = d.id and ud.user_id = $1
	      ) and `+access.Available("d"), userId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []candidateDegree
	for rows.Next() {
		var (
			id, slug, title string
			description     *string
			required        []string
			choose          int
			from            []string
		)
		if err := rows.Scan(&id, &slug, &title, &description, &required, &choose, &from); err != nil {
			return nil, err
		}
		out = append(out, candidateDegree{id: id, def: DegreeDefinition{
			Slug: slug, Title: title, Description: description,
			RequiredSlugs: required, ElectivesChoose: choose, ElectivesFrom: from,
		}})
	}
	return out, rows.Err()
}
