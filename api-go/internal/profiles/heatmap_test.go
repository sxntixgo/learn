package profiles

import (
	"testing"
	"time"
)

func dateUTC(y int, mon time.Month, d, hh, mm int) time.Time {
	return time.Date(y, mon, d, hh, mm, 0, 0, time.UTC)
}

func TestLocalDateKeyAcrossTimezones(t *testing.T) {
	// 23:30 UTC on 2026-03-15 is already the next day in Madrid (CET, +1)…
	instant := dateUTC(2026, 3, 15, 23, 30)
	if got, err := LocalDateKey(instant, "Europe/Madrid"); err != nil || got != "2026-03-16" {
		t.Fatalf("Madrid: %q %v", got, err)
	}
	// …but still the same day in New York (EDT, −4).
	if got, err := LocalDateKey(instant, "America/New_York"); err != nil || got != "2026-03-15" {
		t.Fatalf("New York: %q %v", got, err)
	}
}

func TestLocalDateKeyAcrossDST(t *testing.T) {
	// The night of 2026-03-29 Madrid skips 02:00–03:00; an instant at 01:30
	// UTC (02:30 nominal, shifted to 03:30) still belongs to the 29th.
	instant := dateUTC(2026, 3, 29, 1, 30)
	if got, _ := LocalDateKey(instant, "Europe/Madrid"); got != "2026-03-29" {
		t.Fatalf("DST-spring day key: %q", got)
	}
	// And the window start computed by millisecond arithmetic must not drift
	// a day when it crosses the shift.
	if got, _ := LocalDateKey(instant.AddDate(0, 0, -1), "Europe/Madrid"); got != "2026-03-28" {
		t.Fatalf("day before DST: %q", got)
	}
}

func TestBuildHeatmapDays(t *testing.T) {
	counts := map[string]int{"2026-03-15": 2, "2026-03-14": 7}
	days := BuildHeatmapDays(counts, 2, "2026-03-15") // 14 buckets, oldest → newest
	if len(days) != 14 {
		t.Fatalf("want 14 days, got %d", len(days))
	}
	last := days[13]
	if last.Date != "2026-03-15" || last.Count != 2 {
		t.Fatalf("last bucket: %+v", last)
	}
	if days[12].Date != "2026-03-14" || days[12].Count != 7 {
		t.Fatalf("second-to-last: %+v", days[12])
	}
	if days[0].Date != "2026-03-02" || days[0].Count != 0 { // empty gaps are explicit zeros
		t.Fatalf("first bucket: %+v", days[0])
	}
}

func TestStreakRuns(t *testing.T) {
	// longestRun sorts internally; current counts back from `now`'s day.
	days := map[string]bool{"2026-03-15": true, "2026-03-14": true, "2026-03-10": true}
	if got := longestRun(days); got != 2 {
		t.Fatalf("longestRun: %d", got)
	}
}
