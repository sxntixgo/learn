// Package policy is the authorization matrix and its single chokepoint, Can. A
// missing context denies, an unknown action denies, a role nobody defined
// denies.
//
// There are two roles. A user learns from what is shared with them and makes
// and shares courses of their own; an admin can do all a user can and manages
// the server too. Being an admin says nothing about other people's courses:
// only the owner opens a course to somebody.
//
// testdata/matrix.json is the same table as data; matrix_test.go fails if the
// two disagree. Change both in the same commit.
package policy

// The two roles, as users.role stores them.
const (
	RoleUser  = "user"
	RoleAdmin = "admin"
)

// Actor is who asks. Anonymous is true only for "nobody is signed in"; it is
// redundant with AnonymousID on purpose, and either one alone makes the actor
// anonymous.
type Actor struct {
	ID        string
	Role      string
	Anonymous bool
}

// AnonymousID is the nil UUID, which gen_random_uuid() can never generate, so
// an anonymous id in a query matches no row.
const AnonymousID = "00000000-0000-0000-0000-000000000000"

// IsAnonymous counts either signal, because the failure mode engineered
// against is a caller that constructs an Actor and forgets one of them.
func IsAnonymous(a Actor) bool { return a.Anonymous || a.ID == AnonymousID }

// Course is what a decision about a course needs: who owns it (nil: nobody,
// after its owner's account was deleted or an import on the command line) and
// whether the owner shared it with the actor. A nil *Course in a Resource
// means "no context supplied", which denies every course-scoped action.
type Course struct {
	OwnerID *string
	Shared  bool
}

// Resource is what a route hands Can: the database facts a synchronous
// decision cannot fetch. Absent denies.
type Resource struct {
	Course *Course
	UserID *string
}

// SelfContext builds the resource for an action about one person's own data.
func SelfContext(userID string) Resource { return Resource{UserID: &userID} }

// Str returns a pointer to s, for a Course{OwnerID: ...} written by hand.
func Str(s string) *string { return &s }

// decision is one matrix cell: how a role can say yes, or "no".
type decision int

const (
	dNone decision = iota
	dAllow
	dSelf
	dOwnCourse     // the actor owns it
	dUnownedCourse // nobody owns it
	dSharedCourse  // the owner shared it with the actor
	dReadable      // owned by the actor, or shared with them
)

// name is the cell's spelling in testdata/matrix.json.
func (d decision) name() string {
	return [...]string{"", "Allow", "Self", "OwnCourse", "UnownedCourse", "SharedCourse", "Readable"}[d]
}

func decide(d decision, actor Actor, res Resource) bool {
	own := res.Course != nil && res.Course.OwnerID != nil && *res.Course.OwnerID == actor.ID
	shared := res.Course != nil && !own && res.Course.Shared
	switch d {
	case dAllow:
		return true
	case dSelf:
		return res.UserID != nil && *res.UserID != "" && *res.UserID == actor.ID
	case dOwnCourse:
		return own
	case dUnownedCourse:
		return res.Course != nil && res.Course.OwnerID == nil
	case dSharedCourse:
		return shared
	case dReadable:
		return own || shared
	}
	return false
}

// row is one entry: what every signed-in person may do, and what an admin may
// do on top of that.
type row struct{ user, admin decision }

var matrix = map[string]row{
	"account:manage":             {dNone, dAllow},
	"account:register":           {dAllow, dNone},
	"audit:read":                 {dNone, dAllow},
	"badge:delete":               {dNone, dAllow},
	"badge:export":               {dNone, dAllow},
	"badge:global:define":        {dNone, dAllow},
	"badge:list":                 {dNone, dAllow},
	"badge:update":               {dNone, dAllow},
	"course:leave":               {dSharedCourse, dNone},
	"course:list":                {dAllow, dNone},
	"course:ownership:transfer":  {dOwnCourse, dUnownedCourse},
	"course:people:read":         {dOwnCourse, dNone},
	"course:progress:read":       {dSelf, dNone},
	"course:read":                {dReadable, dNone},
	"course:share":               {dOwnCourse, dNone},
	"course:sync":                {dOwnCourse, dUnownedCourse},
	"course:unowned:list":        {dNone, dAllow},
	"degree:list":                {dNone, dAllow},
	"import:history:read":        {dAllow, dNone},
	"instance:bootstrap":         {dAllow, dNone},
	"instance:settings:read":     {dNone, dAllow},
	"instance:settings:update":   {dNone, dAllow},
	"instance:setup:status":      {dAllow, dNone},
	"lesson:exercise:read":       {dSelf, dNone},
	"lesson:exercise:save":       {dSelf, dNone},
	"lesson:exercise:submit":     {dSelf, dNone},
	"lesson:progress:write":      {dSelf, dNone},
	"lesson:quiz:submit":         {dSelf, dNone},
	"lesson:read":                {dReadable, dNone},
	"me:activity:read":           {dSelf, dNone},
	"me:badges:read":             {dSelf, dNone},
	"me:degrees:read":            {dSelf, dNone},
	"me:delete":                  {dSelf, dNone},
	"me:export":                  {dSelf, dNone},
	"me:heatmap:read":            {dSelf, dNone},
	"me:password:update":         {dSelf, dNone},
	"me:read":                    {dSelf, dNone},
	"me:update":                  {dSelf, dNone},
	"profile:avatar:public:read": {dAllow, dNone},
	"profile:avatar:write":       {dSelf, dNone},
	"profile:public:read":        {dAllow, dNone},
	"profile:read":               {dSelf, dNone},
	"profile:update":             {dSelf, dNone},
	"repo:import":                {dAllow, dNone},
	"search:query":               {dAllow, dNone},
	"session:revoke:all":         {dSelf, dNone},
	"submission:grade":           {dOwnCourse, dNone},
	"submission:queue:read":      {dAllow, dNone},
}

// publicActions is what an anonymous actor may still do: the first setup,
// registering, and the two profile reads that are public by design.
var publicActions = map[string]bool{
	"account:register":           true,
	"instance:bootstrap":         true,
	"instance:setup:status":      true,
	"profile:avatar:public:read": true,
	"profile:public:read":        true,
}

// Can is the single authorization chokepoint: true when actor may perform
// action on res. An unknown action denies; an anonymous actor gets only the
// public set; a role that is neither user nor admin gets nothing.
func Can(actor Actor, action string, res Resource) bool {
	entry, ok := matrix[action]
	if !ok {
		return false
	}
	if IsAnonymous(actor) {
		return publicActions[action]
	}
	switch actor.Role {
	case RoleAdmin:
		return decide(entry.user, actor, res) || decide(entry.admin, actor, res)
	case RoleUser:
		return decide(entry.user, actor, res)
	}
	return false
}
