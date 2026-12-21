package profiles

import (
	"context"
	"fmt"
	"time"

	"github.com/sxntixgo/learn/api-go/internal/db"
)

// The activity-calendar helpers of the retired Node API{heatmap,streaks,day-keys}.ts
// and the section-composing loadProfileModel from profile/load.ts. Day keys are
// "YYYY-MM-DD" local dates; addDaysToKey shifts them in UTC exactly like the
// Date.UTC + setUTCDate it ports (a DST day is still one calendar day).

// LocalDateKey is api's localDateKey — exported for the me/heatmap route.
func LocalDateKey(instant time.Time, timeZone string) (string, error) {
	loc, err := time.LoadLocation(timeZone)
	if err != nil {
		return "", fmt.Errorf("unknown timezone %q: %w", timeZone, err)
	}
	return instant.In(loc).Format("2006-01-02"), nil
}

func addDaysToKey(key string, deltaDays int) (string, error) {
	t, err := time.Parse("2006-01-02", key)
	if err != nil {
		return "", err
	}
	return t.AddDate(0, 0, deltaDays).Format("2006-01-02"), nil
}

// BuildHeatmapDays is api's buildHeatmapDays — exported for the me/heatmap route.
func BuildHeatmapDays(counts map[string]int, weeks int, todayKey string) []HeatmapDay {
	totalDays := weeks * 7
	days := make([]HeatmapDay, 0, totalDays)
	for i := totalDays - 1; i >= 0; i-- {
		date, err := addDaysToKey(todayKey, -i)
		if err != nil {
			date = ""
		}
		days = append(days, HeatmapDay{Date: date, Count: counts[date]})
	}
	return days
}

func longestRun(dayKeys map[string]bool) int {
	sorted := make([]string, 0, len(dayKeys))
	for k := range dayKeys {
		sorted = append(sorted, k)
	}
	// [...set].sort() in JS is lexicographic — and ISO keys sort as dates.
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j] < sorted[j-1]; j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	longest, run := 0, 0
	prev := ""
	for _, key := range sorted {
		next, err := addDaysToKey(prev, 1)
		if prev != "" && err == nil && next == key {
			run++
		} else {
			run = 1
		}
		if run > longest {
			longest = run
		}
		prev = key
	}
	return longest
}

func currentRun(dayKeys map[string]bool, todayKey string) int {
	cursor := todayKey
	if !dayKeys[cursor] {
		c, err := addDaysToKey(todayKey, -1)
		if err != nil {
			return 0
		}
		cursor = c
	}
	count := 0
	for dayKeys[cursor] {
		count++
		next, err := addDaysToKey(cursor, -1)
		if err != nil {
			break
		}
		cursor = next
	}
	return count
}

func streaksFromDayKeys(dayKeys map[string]bool, todayKey string) (current, longest int) {
	return currentRun(dayKeys, todayKey), longestRun(dayKeys)
}

const qDayKeys = `select distinct (occurred_at at time zone $2)::date::text as day
   from activity_events
  where user_id = $1`

func LoadActivityDayKeys(ctx context.Context, q db.Querier, userId, timezone string) (map[string]bool, error) {
	rows, err := q.Query(ctx, qDayKeys, userId, timezone)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := map[string]bool{}
	for rows.Next() {
		var day string
		if err := rows.Scan(&day); err != nil {
			return nil, err
		}
		keys[day] = true
	}
	return keys, rows.Err()
}

// LoadStreaks is activity/day-keys.ts's loadStreaks: current and longest
// streak, derived from the FULL activity history in the learner's timezone.
func LoadStreaks(ctx context.Context, q db.Querier, userId, timezone string, now time.Time) (int, int, error) {
	keys, err := LoadActivityDayKeys(ctx, q, userId, timezone)
	if err != nil {
		return 0, 0, err
	}
	todayKey, err := LocalDateKey(now, timezone)
	if err != nil {
		return 0, 0, err
	}
	current, longest := streaksFromDayKeys(keys, todayKey)
	return current, longest, nil
}

// LoadProfileModel is loadProfileModel(): only the sections the viewer may see
// are ever queried. The timezone default is time/timezone.ts's UTC.
func LoadProfileModel(ctx context.Context, pool *db.Pool, subject *Subject, visibility VisibilityMap, visible map[string]bool, now time.Time) (*Model, error) {
	timezone := "UTC"
	if subject.Timezone != nil && *subject.Timezone != "" {
		timezone = *subject.Timezone
	}

	m := &Model{
		ID:          subject.ID,
		Handle:      subject.Handle,
		Email:       subject.Email,
		DisplayName: subject.DisplayName,
		Bio:         subject.Bio,
		JoinedAt:    subject.JoinedAt,
		Noindex:     subject.Noindex,
		Visibility:  visibility,
		AvatarSha:   subject.AvatarSha,
	}
	m.Sections.Degrees = []Degree{}
	m.Sections.Courses = Courses{Completed: []Course{}, InProgress: []Course{}}
	m.Sections.Feed = []ActivityEvent{}
	m.Sections.Heatmap = Heatmap{Timezone: timezone, Days: []HeatmapDay{}}

	if visible["badges"] {
		badges, err := loadBadges(ctx, pool, subject.ID)
		if err != nil {
			return nil, err
		}
		m.Sections.Badges = badges
	} else {
		m.Sections.Badges = []Badge{}
	}
	if visible["degrees"] {
		degrees, err := loadDegrees(ctx, pool, subject.ID)
		if err != nil {
			return nil, err
		}
		m.Sections.Degrees = degrees
	}
	if visible["courses"] {
		courses, err := loadCourses(ctx, pool, subject.ID)
		if err != nil {
			return nil, err
		}
		m.Sections.Courses = courses
	}
	if visible["activity_feed"] {
		feed, err := loadFeed(ctx, pool, subject.ID)
		if err != nil {
			return nil, err
		}
		m.Sections.Feed = feed
	}
	if visible["activity_heatmap"] {
		heatmap, err := loadHeatmap(ctx, pool, subject.ID, timezone, now)
		if err != nil {
			return nil, err
		}
		m.Sections.Heatmap = heatmap
	}
	return m, nil
}
