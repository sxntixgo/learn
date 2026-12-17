package profiles

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/sxntixgo/learn/api-go/internal/db"
)

// SQL verbatim from api/src/profile/load.ts, avatar-store.ts and the degree
// path of progression/views.ts. Timestamps are read as text already rendered
// in ISO form (toISOString), because every consumer here only serialises them.

const isoText = `at time zone 'utc', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'`

// Subject is ProfileSubject in load.ts — the users row behind a handle, before
// any section loads.
type Subject struct {
	ID          string
	Handle      string
	Email       *string
	DisplayName *string
	Bio         *string
	Noindex     bool
	JoinedAt    string
	Timezone    *string
	IsStudent   bool
	AvatarSha   *string
}

const qSubject = `select u.id, u.handle, u.email, u.display_name, u.bio, u.profile_noindex,
          to_char(u.created_at ` + isoText + `) as created_at,
          u.timezone,
          exists (select 1 from user_roles ur where ur.user_id = u.id and ur.role = 'student') as is_student,
          case when u.avatar_kind = 'upload' then a.sha256 end as avatar_sha
     from users u
     left join user_avatars a on a.user_id = u.id
    where u.handle = $1`

func FindSubject(ctx context.Context, pool *db.Pool, handle string) (*Subject, error) {
	var s Subject
	err := pool.QueryRow(ctx, qSubject, strings.ToLower(handle)).Scan(
		&s.ID, &s.Handle, &s.Email, &s.DisplayName, &s.Bio, &s.Noindex, &s.JoinedAt, &s.Timezone, &s.IsStudent, &s.AvatarSha,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

const qVisibility = "select section, visibility from profile_section_visibility where user_id = $1"

func LoadVisibility(ctx context.Context, pool *db.Pool, userId string) (VisibilityMap, error) {
	rows, err := pool.Query(ctx, qVisibility, userId)
	if err != nil {
		return VisibilityMap{}, err
	}
	defer rows.Close()
	var pairs []struct{ Section, Visibility string }
	for rows.Next() {
		var section, visibility string
		if err := rows.Scan(&section, &visibility); err != nil {
			return VisibilityMap{}, err
		}
		pairs = append(pairs, struct{ Section, Visibility string }{section, visibility})
	}
	return VisibilityMapFrom(pairs), rows.Err()
}

const qBadges = `select b.slug, b.title, b.description, c.slug as course_slug,
          to_char(ub.awarded_at ` + isoText + `) as awarded_at
     from user_badges ub
     join badges b on b.id = ub.badge_id
     left join courses c on c.id = b.course_id
    where ub.user_id = $1
    order by ub.awarded_at desc`

func loadBadges(ctx context.Context, pool *db.Pool, userId string) ([]Badge, error) {
	rows, err := pool.Query(ctx, qBadges, userId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	badges := []Badge{}
	for rows.Next() {
		var b Badge
		if err := rows.Scan(&b.Slug, &b.Title, &b.Description, &b.CourseSlug, &b.AwardedAt); err != nil {
			return nil, err
		}
		badges = append(badges, b)
	}
	return badges, rows.Err()
}

// qDegrees is listDegreeProgress's base query in progression/views.ts. The
// percent itself is computed in code (computeDegreeProgress), from the set of
// completed courses and the imported-catalogue map — both below.
const qDegrees = `select d.slug, d.title, d.description, d.required_slugs, d.electives_choose, d.electives_from,
        to_char(ud.awarded_at ` + isoText + `) as awarded_at, ud.awarded_at is not null as earned
   from degrees d
   left join user_degrees ud on ud.degree_id = d.id and ud.user_id = $1
  order by d.title`

// qCompletedCourses is facts.ts loadCourseProgress, reduced to what the
// completed-set needs; totalLessons > 0 is load-bearing there, so it stays.
const qCompletedCourses = `select c.slug as course_slug,
        count(*)                                                      as total_lessons,
        count(*) filter (where lp.state = 'complete')                 as completed_lessons
   from courses c
   join lessons l on l.course_id = c.id
   join modules m on m.id = l.module_id
   left join lesson_progress lp on lp.lesson_id = l.id and lp.user_id = $1
  where l.archived_at is null and m.archived_at is null
  group by c.slug`

func loadDegrees(ctx context.Context, pool *db.Pool, userId string) ([]Degree, error) {
	rows, err := pool.Query(ctx, qDegrees, userId)
	if err != nil {
		return nil, err
	}
	type degreeRow struct {
		slug, title     string
		description     *string
		requiredSlugs   []string
		electivesChoose int
		electivesFrom   []string
		awardedAt       *string
		earned          bool
	}
	var defs []degreeRow
	for rows.Next() {
		var d degreeRow
		if err := rows.Scan(&d.slug, &d.title, &d.description, &d.requiredSlugs, &d.electivesChoose, &d.electivesFrom, &d.awardedAt, &d.earned); err != nil {
			rows.Close()
			return nil, err
		}
		defs = append(defs, d)
	}
	rows.Close()
	if len(defs) == 0 { // views.ts returns [] before loading any facts
		return []Degree{}, nil
	}

	completed := map[string]bool{}
	cRows, err := pool.Query(ctx, qCompletedCourses, userId)
	if err != nil {
		return nil, err
	}
	for cRows.Next() {
		var slug string
		var total, done int
		if err := cRows.Scan(&slug, &total, &done); err != nil {
			cRows.Close()
			return nil, err
		}
		if total > 0 && done >= total {
			completed[slug] = true
		}
	}
	cRows.Close()

	out := make([]Degree, 0, len(defs))
	for _, d := range defs {
		// computeDegreeProgress, reduced to the fields a profile shows.
		requiredDone := 0
		for _, slug := range d.requiredSlugs {
			if completed[slug] {
				requiredDone++
			}
		}
		electivesDone := 0
		required := map[string]bool{}
		for _, slug := range d.requiredSlugs {
			required[slug] = true
		}
		for _, slug := range d.electivesFrom {
			if !required[slug] && completed[slug] {
				electivesDone++
			}
		}
		slots := len(d.requiredSlugs) + d.electivesChoose
		filled := requiredDone + min(electivesDone, d.electivesChoose)
		percent := 0
		if slots != 0 {
			// Math.round: half rounds up, unlike Go's banker's rounding.
			percent = int(math.Floor(float64(min(filled, slots))/float64(slots)*100 + 0.5))
		}
		out = append(out, Degree{Slug: d.slug, Title: d.title, Description: d.description, Earned: d.earned, AwardedAt: d.awardedAt, Percent: percent})
	}
	return out, rows.Err()
}

const qCourses = `select c.slug,
        c.title,
        count(l.id)::int                                        as total_lessons,
        count(*) filter (where lp.state = 'complete')::int       as completed_lessons
   from enrollments e
   join courses c on c.id = e.course_id
   left join modules m on m.course_id = c.id and m.archived_at is null
   left join lessons l on l.module_id = m.id and l.archived_at is null
   left join lesson_progress lp on lp.lesson_id = l.id and lp.user_id = $1
  where e.user_id = $1 and e.status = 'active'
  group by c.slug, c.title
  order by c.title`

func loadCourses(ctx context.Context, pool *db.Pool, userId string) (Courses, error) {
	rows, err := pool.Query(ctx, qCourses, userId)
	if err != nil {
		return Courses{}, err
	}
	defer rows.Close()
	out := Courses{Completed: []Course{}, InProgress: []Course{}}
	for rows.Next() {
		var c Course
		if err := rows.Scan(&c.Slug, &c.Title, &c.TotalLessons, &c.CompletedLessons); err != nil {
			return Courses{}, err
		}
		if c.TotalLessons > 0 && c.CompletedLessons >= c.TotalLessons {
			out.Completed = append(out.Completed, c)
		} else if c.CompletedLessons > 0 {
			out.InProgress = append(out.InProgress, c)
		}
	}
	return out, rows.Err()
}

const feedLimit = 20

const qFeed = `select ae.type,
        to_char(ae.occurred_at ` + isoText + `) as occurred_at,
        c.slug as course_slug, c.title as course_title,
        l.slug as lesson_slug, l.title as lesson_title
   from activity_events ae
   left join courses c on c.id = ae.course_id
   left join lessons l on l.id = ae.lesson_id
  where ae.user_id = $1
  order by ae.occurred_at desc
  limit $2`

func loadFeed(ctx context.Context, pool *db.Pool, userId string) ([]ActivityEvent, error) {
	rows, err := pool.Query(ctx, qFeed, userId, feedLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	feed := []ActivityEvent{}
	for rows.Next() {
		var e ActivityEvent
		var courseSlug, lessonSlug *string
		var courseTitle, lessonTitle *string
		if err := rows.Scan(&e.Type, &e.OccurredAt, &courseSlug, &courseTitle, &lessonSlug, &lessonTitle); err != nil {
			return nil, err
		}
		if courseSlug != nil {
			e.Course = &feedRef{Slug: courseSlug, Title: courseTitle}
		}
		if lessonSlug != nil {
			e.Lesson = &feedRef{Slug: lessonSlug, Title: lessonTitle}
		}
		feed = append(feed, e)
	}
	return feed, rows.Err()
}

const heatmapWeeks = 53

// Window start and per-day counts exactly as load.ts builds them: the day
// keys are local dates in the reader's zone, and the SQL casts occurred_at
// into that same zone. $4 is "now" — the caller's clock, threaded so a test
// can pin it.
const qHeatmap = `select (occurred_at at time zone $2)::date::text as local_date, count(*)::int as cnt
   from activity_events
  where user_id = $1
    and occurred_at >= ($3::date)::timestamp at time zone $2
  group by local_date`

func loadHeatmap(ctx context.Context, pool *db.Pool, userId string, timezone string, now time.Time) (Heatmap, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return Heatmap{}, fmt.Errorf("unknown timezone %q: %w", timezone, err)
	}
	todayKey := now.In(loc).Format("2006-01-02")
	windowStartKey := now.Add(-time.Duration(heatmapWeeks) * 7 * 24 * time.Hour).In(loc).Format("2006-01-02")

	rows, err := pool.Query(ctx, qHeatmap, userId, timezone, windowStartKey)
	if err != nil {
		return Heatmap{}, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var date string
		var cnt int
		if err := rows.Scan(&date, &cnt); err != nil {
			return Heatmap{}, err
		}
		counts[date] = cnt
	}
	rows.Close()

	days := BuildHeatmapDays(counts, heatmapWeeks, todayKey)
	maxCount := 0
	for _, d := range days {
		if d.Count > maxCount {
			maxCount = d.Count
		}
	}
	current, longest, err := LoadStreaks(ctx, pool, userId, timezone, now)
	if err != nil {
		return Heatmap{}, err
	}
	return Heatmap{Timezone: timezone, Days: days, MaxCount: maxCount, CurrentStreak: current, LongestStreak: longest}, nil
}

// ---- avatar store (avatar-store.ts) ----------------------------------------

const qSaveAvatar1 = `insert into user_avatars (user_id, bytes, content_type, width, height, sha256, updated_at)
     values ($1, $2, $3, $4, $5, $6, now())
on conflict (user_id) do update
        set bytes        = excluded.bytes,
            content_type = excluded.content_type,
            width        = excluded.width,
            height       = excluded.height,
            sha256       = excluded.sha256,
            updated_at   = now()`

const qSaveAvatar2 = `update users set avatar_kind = 'upload' where id = $1`
const qRemoveAvatar1 = `update users set avatar_kind = 'identicon' where id = $1`
const qRemoveAvatar2 = "delete from user_avatars where user_id = $1"

// SaveAvatar and RemoveAvatar run on the caller's transaction, matching
// Node's two client.query calls inside one request.
func SaveAvatar(ctx context.Context, tx pgx.Tx, userId string, bytes []byte, contentType, sha256Hex string) error {
	if _, err := tx.Exec(ctx, qSaveAvatar1, userId, bytes, contentType, avatarEdgePx, avatarEdgePx, sha256Hex); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, qSaveAvatar2, userId)
	return err
}

func RemoveAvatar(ctx context.Context, tx pgx.Tx, userId string) error {
	if _, err := tx.Exec(ctx, qRemoveAvatar1, userId); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, qRemoveAvatar2, userId)
	return err
}

type StoredAvatar struct {
	Bytes       []byte
	ContentType string
	SHA256      string
}

const qAvatarByHandle = `select a.bytes, a.content_type, a.sha256
   from user_avatars a
   join users u on u.id = a.user_id
  where u.handle = $1
    and u.avatar_kind = 'upload'
    and exists (select 1 from user_roles ur where ur.user_id = u.id and ur.role = 'student')`

func LoadAvatarByHandle(ctx context.Context, pool *db.Pool, handle string) (*StoredAvatar, error) {
	var a StoredAvatar
	err := pool.QueryRow(ctx, qAvatarByHandle, strings.ToLower(handle)).Scan(&a.Bytes, &a.ContentType, &a.SHA256)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

const qAvatarDigest = `select a.sha256
   from user_avatars a
   join users u on u.id = a.user_id
  where a.user_id = $1 and u.avatar_kind = 'upload'`

func LoadAvatarDigest(ctx context.Context, pool *db.Pool, userId string) (*string, error) {
	var sha *string
	err := pool.QueryRow(ctx, qAvatarDigest, userId).Scan(&sha)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return sha, nil
}
