package progression

import "math"

// Degree satisfaction and progress — degrees.ts (design §9.2).

// DegreeDefinition is one degree row, as `degrees` stores it.
type DegreeDefinition struct {
	Slug            string
	Title           string
	Description     *string
	RequiredSlugs   []string // must ALL be complete
	ElectivesChoose int      // 0 means the degree declares no electives
	ElectivesFrom   []string
}

// RequirementView is one course a degree names, as a learner sees it.
type RequirementView struct {
	Slug      string  `json:"slug"`
	Title     *string `json:"title"` // null when this instance has not imported it
	Imported  bool    `json:"imported"`
	Completed bool    `json:"completed"`
}

// ElectivesView is the degree's elective block; nil when none are declared.
type ElectivesView struct {
	Choose    int               `json:"choose"`
	From      []RequirementView `json:"from"`
	Completed int               `json:"completed"`
}

// DegreeProgressView mirrors the OpenAPI `DegreeProgress`. AwardedAt is set by
// views.ts as an ISO string or null.
type DegreeProgressView struct {
	Slug           string            `json:"slug"`
	Title          string            `json:"title"`
	Description    *string           `json:"description"`
	Earned         bool              `json:"earned"`
	AwardedAt      any               `json:"awardedAt"` // string | null
	Required       []RequirementView `json:"required"`
	Electives      *ElectivesView    `json:"electives"`
	Satisfiable    bool              `json:"satisfiable"`
	MissingCourses []string          `json:"missingCourses"`
	Percent        int               `json:"percent"`
}

// DegreeContext is computeDegreeProgress's second argument.
type DegreeContext struct {
	ImportedCourses  map[string]string // every imported course: slug -> title
	CompletedCourses map[string]bool   // every live lesson complete
	AwardedAt        *string           // when user_degrees holds an award, else nil
}

func totalSlots(d DegreeDefinition) int { return len(d.RequiredSlugs) + d.ElectivesChoose }

// electiveCandidates: a slug in both required and electives.from would be
// counted twice — one course earning a two-course degree. Required always
// wins; the elective slot stays open.
func electiveCandidates(d DegreeDefinition) []string {
	required := map[string]bool{}
	for _, s := range d.RequiredSlugs {
		required[s] = true
	}
	var out []string
	for _, s := range d.ElectivesFrom {
		if !required[s] {
			out = append(out, s)
		}
	}
	return out
}

// DegreeSatisfied is degrees.ts's degreeSatisfied — the award-path answer.
func DegreeSatisfied(d DegreeDefinition, completed map[string]bool) bool {
	if totalSlots(d) == 0 {
		return false
	}
	for _, slug := range d.RequiredSlugs {
		if !completed[slug] {
			return false
		}
	}
	done := 0
	for _, slug := range electiveCandidates(d) {
		if completed[slug] {
			done++
		}
	}
	return done >= d.ElectivesChoose
}

func requirementView(slug string, ctx DegreeContext) RequirementView {
	title, imported := ctx.ImportedCourses[slug]
	v := RequirementView{Slug: slug, Imported: imported, Completed: ctx.CompletedCourses[slug]}
	if imported {
		t := title
		v.Title = &t
	}
	return v
}

// ComputeDegreeProgress is degrees.ts's computeDegreeProgress. Electives.from
// lists ALL declared electives (even a slug also in required — it renders as
// uncompleted there on purpose); missingCourses keeps duplicates from the
// [...required, ...electiveViews] scan exactly as JS does.
func ComputeDegreeProgress(d DegreeDefinition, ctx DegreeContext) DegreeProgressView {
	required := make([]RequirementView, 0, len(d.RequiredSlugs))
	for _, s := range d.RequiredSlugs {
		required = append(required, requirementView(s, ctx))
	}
	electiveViews := make([]RequirementView, 0, len(d.ElectivesFrom))
	for _, s := range d.ElectivesFrom {
		electiveViews = append(electiveViews, requirementView(s, ctx))
	}

	electivesDone := 0
	for _, s := range electiveCandidates(d) {
		if ctx.CompletedCourses[s] {
			electivesDone++
		}
	}
	requiredDone := 0
	for _, r := range required {
		if r.Completed {
			requiredDone++
		}
	}

	slots := totalSlots(d)
	filled := requiredDone + min(electivesDone, d.ElectivesChoose)
	percent := 0
	if slots != 0 {
		percent = int(math.Round(float64(min(filled, slots)) / float64(slots) * 100))
	}

	var missing []string
	all := append(append([]RequirementView{}, required...), electiveViews...)
	for _, r := range all {
		if !r.Imported {
			missing = append(missing, r.Slug)
		}
	}
	if missing == nil {
		missing = []string{}
	}

	view := DegreeProgressView{
		Slug: d.Slug, Title: d.Title, Description: d.Description,
		Earned: ctx.AwardedAt != nil, AwardedAt: awardedAtJSON(ctx.AwardedAt),
		Required: required, Satisfiable: len(missing) == 0,
		MissingCourses: missing, Percent: percent,
	}
	if d.ElectivesChoose > 0 || len(d.ElectivesFrom) > 0 {
		view.Electives = &ElectivesView{Choose: d.ElectivesChoose, From: electiveViews, Completed: electivesDone}
	}
	return view
}

// awardedAtJSON renders *string as the string-or-null JSON the views promise.
func awardedAtJSON(t *string) any {
	if t == nil {
		return nil
	}
	return *t
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
