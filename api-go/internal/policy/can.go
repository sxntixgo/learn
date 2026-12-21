// Package policy is the port of the retired Node implementation: the §5 authorization
// matrix and its single chokepoint, Can. Same action vocabulary, same cells,
// same failure modes — a missing context denies, an unknown action denies, an
// admin absorbs the learner roles instead of combining with them.
//
// testdata/matrix.json was extracted from the retired TypeScript matrix and
// matrix_test.go fails if this table disagrees with it cell for cell. When an
// action's cells change: edit the JSON in the same commit that edits can.go's
// row it touches.
package policy

// Actor mirrors the TS Actor: a subject plus its roles. Anonymous is true
// only for "nobody is signed in"; like the TS original it is redundant with
// AnonymousID on purpose, and either one alone makes the actor anonymous.
type Actor struct {
	ID        string
	Roles     []string
	Anonymous bool
}

// AnonymousID is ANONYMOUS_ACTOR.id — the nil UUID, which gen_random_uuid()
// can never generate, so an anonymous id in a query matches no row.
const AnonymousID = "00000000-0000-0000-0000-000000000000"

// IsAnonymous is isAnonymous(): either signal counts, because the failure
// mode engineered against is a caller that constructs an Actor and forgets
// one of them.
func IsAnonymous(a Actor) bool { return a.Anonymous || a.ID == AnonymousID }

// Course is the course-scoped decision context: `courses.owner_id` (nil = the
// instance's own, unowned content) and `courses.visibility`. A nil *Course*
// in a Resource means "no context supplied", which denies every
// course-scoped action — including the admin override. OwnerID must point at
// a non-empty string or be nil; an empty one is not constructible from any
// route (the TS side treats it as no-context).
//
// Visibility is only read by the two visibility-aware decisions below; any
// value other than "open"/"restricted"/"hidden" counts as absent there, so
// routes that forgot to select it deny rather than guess.
type Course struct {
	OwnerID    *string
	Visibility string
}

// Resource is what a route hands Can: the database facts a synchronous
// decision cannot fetch. Every field optional; every decision checks its own
// defensively — absent denies.
type Resource struct {
	Course          *Course
	UserID          *string
	BudgetRemaining *float64
}

// SelfContext builds the resource for an action about one person's own data.
func SelfContext(userID string) Resource { return Resource{UserID: &userID} }

// Str returns a pointer to s — routes building Course{OwnerID: ...} from a
// nullable column use it on the non-null side of their scan.
func Str(s string) *string { return &s }

// decision is one matrix cell: the five ways a role can say yes (can.ts's
// Decision functions), plus "no".
type decision int

const (
	dNone decision = iota
	dAllow
	dSelf
	dOwnCourse
	dAnyCourse
	dUnownedCourse
	dStudentVisibleOrOwn
	dStudentEnrollable
	dFromBudget
)

// name is the cell's spelling in can.ts, used by matrix_test.go to compare
// against testdata/matrix.json.
func (d decision) name() string {
	switch d {
	case dAllow:
		return "Allow"
	case dSelf:
		return "Self"
	case dOwnCourse:
		return "OwnCourse"
	case dAnyCourse:
		return "AnyCourse"
	case dUnownedCourse:
		return "UnownedCourse"
	case dStudentVisibleOrOwn:
		return "StudentVisibleOrOwn"
	case dStudentEnrollable:
		return "StudentEnrollable"
	case dFromBudget:
		return "FromBudget"
	}
	return ""
}

func decide(d decision, actor Actor, res Resource) bool {
	switch d {
	case dAllow:
		return true
	case dSelf:
		return res.UserID != nil && *res.UserID != "" && *res.UserID == actor.ID
	case dOwnCourse:
		return res.Course != nil && res.Course.OwnerID != nil && *res.Course.OwnerID == actor.ID
	case dAnyCourse:
		return res.Course != nil
	case dUnownedCourse:
		return res.Course != nil && res.Course.OwnerID == nil
	case dStudentVisibleOrOwn:
		if res.Course == nil {
			return false
		}
		if res.Course.OwnerID != nil && *res.Course.OwnerID == actor.ID {
			return true // ownership first, visibility never consulted
		}
		return res.Course.Visibility == "open" || res.Course.Visibility == "restricted"
	case dStudentEnrollable:
		if res.Course == nil {
			return false
		}
		if res.Course.OwnerID != nil && *res.Course.OwnerID == actor.ID {
			return true
		}
		return res.Course.Visibility == "open"
	case dFromBudget:
		return res.BudgetRemaining != nil && *res.BudgetRemaining > 0
	}
	return false
}

// row is one MATRIX entry: the cell per role. A role with no entry denies;
// there is no fallback and no wildcard, same as TS.
type row struct{ student, teacher, admin decision }

var matrix = map[string]row{
	"audit:read":                    {dNone, dNone, dAllow},
	"badge:delete":                  {dNone, dNone, dAllow},
	"badge:export":                  {dNone, dNone, dAllow},
	"badge:global:define":           {dNone, dNone, dAllow},
	"badge:list":                    {dNone, dNone, dAllow},
	"badge:update":                  {dNone, dNone, dAllow},
	"course:badge:create":           {dNone, dOwnCourse, dNone},
	"course:enrol":                  {dStudentEnrollable, dNone, dNone},
	"course:leave":                  {dAnyCourse, dNone, dNone},
	"course:list":                   {dAllow, dNone, dNone},
	"course:manage:list":            {dNone, dAllow, dAllow},
	"course:manage:read":            {dNone, dOwnCourse, dAnyCourse},
	"course:ownership:transfer":     {dNone, dNone, dAnyCourse},
	"course:progress:read":          {dSelf, dNone, dNone},
	"course:read":                   {dStudentVisibleOrOwn, dNone, dNone},
	"course:students:progress:read": {dNone, dOwnCourse, dNone},
	"course:sync":                   {dNone, dOwnCourse, dUnownedCourse},
	"course:visibility:set":         {dNone, dOwnCourse, dAnyCourse},
	"degree:define":                 {dNone, dNone, dAllow},
	"degree:list":                   {dNone, dNone, dAllow},
	"import:history:read":           {dNone, dAllow, dAllow},
	"instance:bootstrap":            {dAllow, dAllow, dAllow},
	"instance:settings:read":        {dNone, dNone, dAllow},
	"instance:settings:update":      {dNone, dNone, dAllow},
	"instance:setup:status":         {dAllow, dAllow, dAllow},
	"invite:accept":                 {dAllow, dAllow, dAllow},
	"invite:budget:grant":           {dNone, dNone, dAllow},
	"invite:course:create":          {dNone, dOwnCourse, dAnyCourse},
	"invite:list":                   {dNone, dAllow, dAllow},
	"invite:platform:create":        {dNone, dFromBudget, dAllow},
	"invite:preview":                {dAllow, dAllow, dAllow},
	"invite:revoke":                 {dNone, dAllow, dAllow},
	"lesson:exercise:read":          {dSelf, dNone, dNone},
	"lesson:exercise:save":          {dSelf, dNone, dNone},
	"lesson:exercise:submit":        {dSelf, dNone, dNone},
	"lesson:progress:write":         {dSelf, dNone, dNone},
	"lesson:quiz:submit":            {dSelf, dNone, dNone},
	"lesson:read":                   {dStudentVisibleOrOwn, dNone, dNone},
	"me:activity:read":              {dSelf, dNone, dNone},
	"me:badges:read":                {dSelf, dNone, dNone},
	"me:degrees:read":               {dSelf, dNone, dNone},
	"me:delete":                     {dSelf, dSelf, dNone},
	"me:export":                     {dSelf, dSelf, dNone},
	"me:heatmap:read":               {dSelf, dNone, dNone},
	"me:password:update":            {dSelf, dSelf, dSelf},
	"me:read":                       {dSelf, dSelf, dSelf},
	"me:update":                     {dSelf, dSelf, dSelf},
	"profile:avatar:public:read":    {dAllow, dAllow, dAllow},
	"profile:avatar:write":          {dSelf, dNone, dNone},
	"profile:public:read":           {dAllow, dAllow, dAllow},
	"profile:read":                  {dSelf, dNone, dNone},
	"profile:update":                {dSelf, dNone, dNone},
	"repo:import":                   {dNone, dAllow, dAllow},
	"role:assign":                   {dNone, dNone, dAllow},
	"rubric:score":                  {dNone, dOwnCourse, dAnyCourse},
	"search:query":                  {dAllow, dNone, dNone},
	"session:revoke:all":            {dSelf, dSelf, dSelf},
	"submission:grade":              {dNone, dOwnCourse, dAnyCourse},
	"submission:queue:read":         {dNone, dAllow, dNone},
	"user:list":                     {dNone, dNone, dAllow},
}

// publicActions is PUBLIC_ACTIONS: what an anonymous actor may still do —
// unauthenticated ROUTES (setup status, bootstrap, invite preview/accept) and
// the two §11 profile reads that are data-by-design.
var publicActions = map[string]bool{
	"instance:setup:status":      true,
	"instance:bootstrap":         true,
	"profile:public:read":        true,
	"profile:avatar:public:read": true,
	"invite:preview":             true,
	"invite:accept":              true,
}

// effectiveRoles drops unknown role strings and collapses to admin-only when
// admin is present (§5.1: migration 0005 makes the mixed state unreachable in
// the database; this makes it harmless everywhere else).
func effectiveRoles(actor Actor) []string {
	var roles []string
	admin := false
	for _, r := range actor.Roles {
		switch r {
		case "student", "teacher":
			roles = append(roles, r)
		case "admin":
			admin = true
		}
	}
	if admin {
		return []string{"admin"}
	}
	return roles
}

// Can is the single authorization chokepoint: true when actor may perform
// action on res. An unknown action denies; an anonymous actor gets only the
// public set; otherwise any effective role whose cell says yes decides it.
func Can(actor Actor, action string, res Resource) bool {
	entry, ok := matrix[action]
	if !ok {
		return false
	}
	if IsAnonymous(actor) {
		return publicActions[action]
	}
	for _, role := range effectiveRoles(actor) {
		var d decision
		switch role {
		case "student":
			d = entry.student
		case "teacher":
			d = entry.teacher
		case "admin":
			d = entry.admin
		}
		if d != dNone && decide(d, actor, res) {
			return true
		}
	}
	return false
}

// Discoverable is §12's existence question: may a course be disclosed to this
// actor at all — either of its two doors (course:read for a browsing student,
// course:manage:read for the settings screen) admitting them. Routes answer
// 404, not 403, to a hidden course it answers false for.
func Discoverable(actor Actor, ownerID *string, visibility string) bool {
	res := Resource{Course: &Course{OwnerID: ownerID, Visibility: visibility}}
	return Can(actor, "course:read", res) || Can(actor, "course:manage:read", res)
}
