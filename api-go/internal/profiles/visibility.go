package profiles

// Per-section profile visibility (design §11) — the deny-by-default half of
// api/src/profile/visibility.ts. An absent row is private, and so is any value
// this code does not recognise; the section vocabulary is closed here exactly
// as migration 0014's check constraint closes it.

// ViewerRelation mirrors visibility.ts: the owner, another signed-in account,
// or nobody.
type ViewerRelation string

const (
	ViewerOwner     ViewerRelation = "owner"
	ViewerSignedIn  ViewerRelation = "signed_in"
	ViewerAnonymous ViewerRelation = "anonymous"
)

// VisibilityMap is one entry per section in PROFILE_SECTIONS order — the same
// fixed key order Node's null-prototype object serialises. Field order here IS
// that order, so json.Marshal emits it identically. Unknown stored values map
// to private exactly as parseVisibility() does.
type VisibilityMap struct {
	Badges          string `json:"badges"`
	Degrees         string `json:"degrees"`
	Courses         string `json:"courses"`
	ActivityFeed    string `json:"activity_feed"`
	ActivityHeatmap string `json:"activity_heatmap"`
}

// profileSections is PROFILE_SECTIONS: the closed vocabulary, in serialization
// order.
var profileSections = []string{"badges", "degrees", "courses", "activity_feed", "activity_heatmap"}

func isProfileSection(v string) bool {
	for _, s := range profileSections {
		if s == v {
			return true
		}
	}
	return false
}

func isSectionVisibility(v string) bool {
	switch v {
	case "private", "signed_in", "public":
		return true
	}
	return false
}

// VisibilityMapFrom folds profile_section_visibility rows into a map; anything
// unrecognised — section or value — cannot open a section (or create one).
func VisibilityMapFrom(rows []struct{ Section, Visibility string }) VisibilityMap {
	m := VisibilityMap{"private", "private", "private", "private", "private"}
	set := func(section, visibility string) {
		if !isSectionVisibility(visibility) {
			visibility = "private"
		}
		switch section {
		case "badges":
			m.Badges = visibility
		case "degrees":
			m.Degrees = visibility
		case "courses":
			m.Courses = visibility
		case "activity_feed":
			m.ActivityFeed = visibility
		case "activity_heatmap":
			m.ActivityHeatmap = visibility
		}
	}
	for _, r := range rows {
		if !isProfileSection(r.Section) {
			continue
		}
		set(r.Section, r.Visibility)
	}
	return m
}

func (m VisibilityMap) of(section string) string {
	switch section {
	case "badges":
		return m.Badges
	case "degrees":
		return m.Degrees
	case "courses":
		return m.Courses
	case "activity_feed":
		return m.ActivityFeed
	case "activity_heatmap":
		return m.ActivityHeatmap
	}
	return "private"
}

// IsSectionVisibleTo is visibility.ts's matrix: the owner sees everything, a
// signed-in stranger sees signed_in and public, an anonymous reader only
// public.
func IsSectionVisibleTo(visibility string, viewer ViewerRelation) bool {
	switch viewer {
	case ViewerOwner:
		return true
	case ViewerSignedIn:
		return visibility == "signed_in" || visibility == "public"
	case ViewerAnonymous:
		return visibility == "public"
	}
	return false
}

// VisibleSectionsFor returns the set of section names `viewer` may see.
func VisibleSectionsFor(m VisibilityMap, viewer ViewerRelation) map[string]bool {
	out := map[string]bool{}
	for _, s := range profileSections {
		if IsSectionVisibleTo(m.of(s), viewer) {
			out[s] = true
		}
	}
	return out
}
