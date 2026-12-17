package search

import (
	"strings"
	"testing"
)

// Pure halves of api/src/search/query.ts: clampLimit, renderSnippet and the
// route's parseInt-based limit parsing. The SQL itself is exercised by the
// contract suite against the real database.

func TestClampLimit(t *testing.T) {
	cases := []struct {
		in   *int
		want int
	}{
		{nil, 20}, // DEFAULT_LIMIT
		{ptr(5), 5},
		{ptr(1), 1},
		{ptr(0), 1},    // Math.max(1, …)
		{ptr(-3), 1},   //
		{ptr(999), 50}, // MAX_LIMIT
		{ptr(247), 50}, //
	}
	for _, c := range cases {
		if got := clampLimit(c.in); got != c.want {
			t.Errorf("clampLimit(%v) = %d, want %d", deref(c.in), got, c.want)
		}
	}
}

func TestParseQueryLimit(t *testing.T) {
	cases := []struct {
		in   string
		val  int
		okay bool
	}{
		{"20", 20, true},
		{"50", 50, true},
		{"-5", -5, true}, // parseInt parses it; clampLimit sends it to 1
		{"+7", 7, true},
		{"  12x", 12, true}, // parseInt ignores the trailing junk
		{"1e3", 1, true},    // parseInt stops at 'e'
		{"abc", 0, false},   // NaN → treated as absent everywhere downstream
		{"", 0, false},      //
		{"0x10", 0, true},   // parseInt("0x10", 10) === 0 (parses "0" and stops)
	}
	for _, c := range cases {
		got, ok := parseQueryLimit(c.in)
		if got != c.val || ok != c.okay {
			t.Errorf("parseQueryLimit(%q) = (%d,%v), want (%d,%v)", c.in, got, ok, c.val, c.okay)
		}
	}
}

func TestTruncateQuery(t *testing.T) {
	long := strings.Repeat("é", 250)
	if got := truncateRunes(long, 200); len([]rune(got)) != 200 || !strings.HasPrefix(got, "éé") {
		t.Errorf("truncateRunes did not cut to 200 characters: %d runes", len([]rune(got)))
	}
	if got := truncateRunes("short", 200); got != "short" {
		t.Errorf("truncateRunes changed a short string: %q", got)
	}
}

func TestRenderSnippet(t *testing.T) {
	const start, end = "\x01", "\x02"
	cases := []struct{ in, want string }{
		{"plain text", "plain text"},
		{start + "hit" + end, "<mark>hit</mark>"},
		// The author's own angle brackets escape; only the sentinels become tags.
		{"3 < 5 and & \"stuff\"", "3 &lt; 5 and &amp; &quot;stuff&quot;"},
		{"<script>" + start + "x" + end, "&lt;script&gt;<mark>x</mark>"},
		{start + "a&amp;b" + end, "<mark>a&amp;amp;b</mark>"}, // ampersands in prose escape too
	}
	for _, c := range cases {
		if got := renderSnippet(c.in); got != c.want {
			t.Errorf("renderSnippet(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestGroupRows(t *testing.T) {
	const start, end = "\x01", "\x02"
	rows := []searchRow{
		{"go", "Go Tour", "l1", "Goroutines", "s1"},
		{"rust", "Rust Book", "r1", "Ownership", "s2"},
		{"go", "Go Tour", "l2", "Channels", start + "s3" + end},
	}

	groups := groupRows(rows)
	if len(groups) != 2 || groups[0].CourseSlug != "go" || groups[1].CourseSlug != "rust" {
		t.Fatalf("group order wrong: %+v", groups)
	}
	if len(groups[0].Lessons) != 2 || groups[0].Lessons[1].LessonSlug != "l2" {
		t.Errorf("first course lessons wrong: %+v", groups[0].Lessons)
	}
	if groups[0].Lessons[1].Snippet != "<mark>s3</mark>" {
		t.Errorf("snippet not rendered: %q", groups[0].Lessons[1].Snippet)
	}
}

func ptr(i int) *int { return &i }
func deref(p *int) any {
	if p == nil {
		return "nil"
	}
	return *p
}
