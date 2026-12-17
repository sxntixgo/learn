package profiles

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// The payload shapes of api/src/profile/serialize.ts. Two serializers on
// purpose: the viewer one FILTERS by visibility, the public one is an explicit
// field allowlist whose section payloads are rebuilt field by field — a
// profileActivityEvent loses lesson.slug there, which is the difference a
// pass-through would leak.

type AvatarDescriptor struct {
	Kind string  `json:"kind"`
	Seed string  `json:"seed"`
	URL  *string `json:"url,omitempty"` // present only for uploads; carries the digest as cache-buster
}

type Badge struct {
	Slug        string  `json:"slug"`
	Title       string  `json:"title"`
	Description *string `json:"description"`
	CourseSlug  *string `json:"courseSlug"`
	AwardedAt   *string `json:"awardedAt"`
}

type Degree struct {
	Slug        string  `json:"slug"`
	Title       string  `json:"title"`
	Description *string `json:"description"`
	Earned      bool    `json:"earned"`
	AwardedAt   *string `json:"awardedAt"`
	Percent     int     `json:"percent"`
}

type Course struct {
	Slug             string `json:"slug"`
	Title            string `json:"title"`
	TotalLessons     int    `json:"totalLessons"`
	CompletedLessons int    `json:"completedLessons"`
}

type Courses struct {
	Completed  []Course `json:"completed"`
	InProgress []Course `json:"inProgress"`
}

// lesson is {slug?, title}: the public rebuild drops slug, so the type carries
// it as omitempty and PublicActivityEvent() clears it.
type feedRef struct {
	Slug  *string `json:"slug,omitempty"`
	Title *string `json:"title"`
}

type ActivityEvent struct {
	Type       string   `json:"type"`
	OccurredAt string   `json:"occurredAt"`
	Course     *feedRef `json:"course"`
	Lesson     *feedRef `json:"lesson"`
}

type HeatmapDay struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
}

type Heatmap struct {
	Timezone      string       `json:"timezone"`
	Days          []HeatmapDay `json:"days"`
	MaxCount      int          `json:"maxCount"`
	CurrentStreak int          `json:"currentStreak"`
	LongestStreak int          `json:"longestStreak"`
}

// SectionData is everything behind the five toggleable sections. Empty values
// are what an unloaded section shows: empty arrays, never null (§11 header).
type SectionData struct {
	Badges  []Badge  `json:"badges"`
	Degrees []Degree `json:"degrees"`
	Courses Courses  `json:"courses"`
	Feed    []ActivityEvent
	Heatmap Heatmap
}

// Model is the ProfileModel of load.ts — including email, which nothing here
// ever serialises.
type Model struct {
	ID          string
	Handle      string
	Email       *string
	DisplayName *string
	Bio         *string
	JoinedAt    string
	Noindex     bool
	Visibility  VisibilityMap
	Sections    SectionData
	AvatarSha   *string
}

// AvatarSeed is avatarSeed(): the first 16 hex of sha256("identicon:"+userId) —
// a stable seed derived from the person, not the picture.
func AvatarSeed(userId string) string {
	sum := sha256.Sum256([]byte("identicon:" + userId))
	return hex.EncodeToString(sum[:])[:16]
}

// AvatarDescriptorFor is avatarDescriptorFor(): falsy digest means identicon and
// NO url key at all; uploads get the cache-busting URL with the 16-hex prefix.
func AvatarDescriptorFor(id, handle string, avatarSha *string) AvatarDescriptor {
	seed := AvatarSeed(id)
	if avatarSha == nil || *avatarSha == "" {
		return AvatarDescriptor{Kind: "identicon", Seed: seed}
	}
	url := fmt.Sprintf("/api/v1/profiles/%s/avatar?v=%s", escapeURIComponent(handle), (*avatarSha)[:min(16, len(*avatarSha))])
	return AvatarDescriptor{Kind: "upload", Seed: seed, URL: &url}
}

// escapeURIComponent matches encodeURIComponent for every handle this app can
// store (migration 0005 makes them [a-z0-9_-], so it is a no-op there) while
// staying honest if that ever changes.
func escapeURIComponent(s string) string {
	const hexDigits = "0123456789ABCDEF"
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '-' || c == '_' || c == '.' || c == '!' || c == '~' || c == '*' || c == '\'' ||
			(c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			out = append(out, c)
			continue
		}
		for _, b := range []byte{c} { // handles are ASCII; non-ASCII bytes map to UTF-8 octets like JS does per-octet
			out = append(out, '%', hexDigits[b>>4], hexDigits[b&0xf])
		}
	}
	return string(out)
}

// ---- response shapes -------------------------------------------------------

type sectionsView struct {
	Badges  *[]Badge         `json:"badges,omitempty"`
	Degrees *[]Degree        `json:"degrees,omitempty"`
	Courses *Courses         `json:"courses,omitempty"`
	Feed    *[]ActivityEvent `json:"activity_feed,omitempty"`
	Heatmap *Heatmap         `json:"activity_heatmap,omitempty"`
}

// ProfileView is the serialized profile: identical bytes from either
// serializer until a field forgets to be in the allowlist.
type ProfileView struct {
	Handle      string           `json:"handle"`
	DisplayName *string          `json:"displayName"`
	Bio         *string          `json:"bio"`
	JoinedAt    string           `json:"joinedAt"`
	Avatar      AvatarDescriptor `json:"avatar"`
	Noindex     bool             `json:"noindex"`
	Viewer      ViewerRelation   `json:"viewer"`
	Sections    sectionsView     `json:"sections"`
	Visibility  *VisibilityMap   `json:"visibility,omitempty"` // owner only — absent for everybody else
}

// SerializeProfile is serializeProfile(): the one place the choice between the
// two serializers is made.
func SerializeProfile(m *Model, viewer ViewerRelation) ProfileView {
	if viewer == ViewerAnonymous {
		return publicProfile(m)
	}
	view := ProfileView{
		Handle:      m.Handle,
		DisplayName: m.DisplayName,
		Bio:         m.Bio,
		JoinedAt:    m.JoinedAt,
		Avatar:      AvatarDescriptorFor(m.ID, m.Handle, m.AvatarSha),
		Noindex:     m.Noindex,
		Viewer:      viewer,
		Sections:    sectionsFor(m, viewer),
	}
	if viewer == ViewerOwner {
		v := m.Visibility
		view.Visibility = &v
	}
	return view
}

func sectionsFor(m *Model, viewer ViewerRelation) sectionsView {
	visible := VisibleSectionsFor(m.Visibility, viewer)
	var out sectionsView
	badges, degrees := append([]Badge{}, m.Sections.Badges...), append([]Degree{}, m.Sections.Degrees...)
	feed := append([]ActivityEvent{}, m.Sections.Feed...)
	courses, heatmap := m.Sections.Courses, m.Sections.Heatmap
	if visible["badges"] {
		out.Badges = &badges
	}
	if visible["degrees"] {
		out.Degrees = &degrees
	}
	if visible["courses"] {
		out.Courses = &courses
	}
	if visible["activity_feed"] {
		out.Feed = &feed
	}
	if visible["activity_heatmap"] {
		out.Heatmap = &heatmap
	}
	return out
}

// publicProfile is serializePublicProfile(): the PUBLIC_FIELD_BUILDERS allowlist.
// No field reaches the payload except through this function body, and each
// section object is REBUILT key by key (publicSections) rather than passed
// through — that is what keeps lesson.slug out of the feed.
func publicProfile(m *Model) ProfileView {
	visible := VisibleSectionsFor(m.Visibility, ViewerAnonymous)
	var s sectionsView
	if visible["badges"] {
		badges := make([]Badge, 0, len(m.Sections.Badges))
		for _, b := range m.Sections.Badges {
			badges = append(badges, Badge{Slug: b.Slug, Title: b.Title, Description: b.Description, CourseSlug: b.CourseSlug, AwardedAt: b.AwardedAt})
		}
		s.Badges = &badges
	}
	if visible["degrees"] {
		degrees := make([]Degree, 0, len(m.Sections.Degrees))
		for _, d := range m.Sections.Degrees {
			degrees = append(degrees, Degree{Slug: d.Slug, Title: d.Title, Description: d.Description, Earned: d.Earned, AwardedAt: d.AwardedAt, Percent: d.Percent})
		}
		s.Degrees = &degrees
	}
	if visible["courses"] {
		rebuild := func(cs []Course) []Course {
			out := make([]Course, 0, len(cs))
			for _, c := range cs {
				out = append(out, Course{Slug: c.Slug, Title: c.Title, TotalLessons: c.TotalLessons, CompletedLessons: c.CompletedLessons})
			}
			return out
		}
		s.Courses = &Courses{Completed: rebuild(m.Sections.Courses.Completed), InProgress: rebuild(m.Sections.Courses.InProgress)}
	}
	if visible["activity_feed"] {
		feed := make([]ActivityEvent, 0, len(m.Sections.Feed))
		for _, e := range m.Sections.Feed {
			feed = append(feed, publicActivityEvent(e))
		}
		s.Feed = &feed
	}
	if visible["activity_heatmap"] {
		h := m.Sections.Heatmap
		days := make([]HeatmapDay, 0, len(h.Days))
		for _, d := range h.Days {
			days = append(days, HeatmapDay{Date: d.Date, Count: d.Count})
		}
		s.Heatmap = &Heatmap{Timezone: h.Timezone, Days: days, MaxCount: h.MaxCount, CurrentStreak: h.CurrentStreak, LongestStreak: h.LongestStreak}
	}
	return ProfileView{
		Handle:      m.Handle,
		DisplayName: m.DisplayName,
		Bio:         m.Bio,
		JoinedAt:    m.JoinedAt,
		Avatar:      AvatarDescriptorFor(m.ID, m.Handle, m.AvatarSha),
		Noindex:     m.Noindex,
		Viewer:      ViewerAnonymous,
		Sections:    s,
	}
}

func publicActivityEvent(e ActivityEvent) ActivityEvent {
	out := ActivityEvent{Type: e.Type, OccurredAt: e.OccurredAt}
	if e.Course != nil {
		out.Course = &feedRef{Slug: e.Course.Slug, Title: e.Course.Title}
	}
	if e.Lesson != nil {
		// title only — the lesson slug is not public.
		out.Lesson = &feedRef{Title: e.Lesson.Title}
	}
	return out
}
