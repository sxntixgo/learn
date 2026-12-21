package policy

import (
	"encoding/json"
	"os"
	"sort"
	"testing"
)

// matrix_test.go is the contract between internal/policy and this port.
// testdata/matrix.json was extracted from the retired TypeScript can.ts by its
// generator; it is now fixed data. If a cell here disagrees, one side drifted —
// edit the JSON in the same commit that changes can.go's row it touches.

type matrixFile struct {
	Actions map[string]struct {
		Student *string `json:"student"`
		Teacher *string `json:"teacher"`
		Admin   *string `json:"admin"`
	} `json:"actions"`
	Public []string `json:"public"`
}

func loadMatrix(t *testing.T) matrixFile {
	t.Helper()
	raw, err := os.ReadFile("testdata/matrix.json")
	if err != nil {
		t.Fatalf("testdata/matrix.json missing: %v", err)
	}
	var f matrixFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("testdata/matrix.json: %v", err)
	}
	return f
}

func cellName(d decision) *string {
	if d == dNone {
		return nil
	}
	n := d.name()
	return &n
}

// TestMatrixMatchesTypeScriptSource compares the Go table to the extracted TS
// matrix action for action, role for role, in both directions.
func TestMatrixMatchesTypeScriptSource(t *testing.T) {
	f := loadMatrix(t)

	if len(f.Actions) != len(matrix) {
		t.Errorf("matrix has %d actions, can.ts has %d", len(matrix), len(f.Actions))
	}

	cells := [3]*string{} // student, teacher, admin — same order as row
	for action, want := range f.Actions {
		gotRow, ok := matrix[action]
		if !ok {
			t.Errorf("action %q is in can.ts but not in the Go matrix", action)
			continue
		}
		cells[0], cells[1], cells[2] = cellName(gotRow.student), cellName(gotRow.teacher), cellName(gotRow.admin)
		for i, want := range []*string{want.Student, want.Teacher, want.Admin} {
			got := cells[i]
			if (got == nil) != (want == nil) || (got != nil && *got != *want) {
				t.Errorf("%s role %d: Go=%v can.ts=%v", action, i, strOf(got), strOf(want))
			}
		}
	}
	for action := range matrix {
		if _, ok := f.Actions[action]; !ok {
			t.Errorf("action %q is in the Go matrix but not in can.ts", action)
		}
	}
}

func strOf(p *string) string {
	if p == nil {
		return "—"
	}
	return *p
}

// TestPublicActionsMatchTypeScriptSource pins PUBLIC_ACTIONS as a set.
func TestPublicActionsMatchTypeScriptSource(t *testing.T) {
	f := loadMatrix(t)
	sort.Strings(f.Public)

	var got []string
	for a := range publicActions {
		got = append(got, a)
	}
	sort.Strings(got)

	if len(got) != len(f.Public) {
		t.Fatalf("public set has %d actions, can.ts has %d: %v vs %v", len(got), len(f.Public), got, f.Public)
	}
	for i := range got {
		if got[i] != f.Public[i] {
			t.Errorf("public[%d]: Go=%s can.ts=%s", i, got[i], f.Public[i])
		}
	}
}

// The behavior side of the same contract — the properties can.ts's header
// claims and its test file pins.

var (
	student = Actor{ID: "11111111-1111-4111-8111-111111111111", Roles: []string{"student"}}
	teacher = Actor{ID: "22222222-2222-4222-8222-222222222222", Roles: []string{"teacher"}}
	admin   = Actor{ID: "33333333-3333-4333-8333-333333333333", Roles: []string{"admin"}}
	anon    = Actor{ID: AnonymousID, Anonymous: true}
)

func course(owner *Course) Resource { return Resource{Course: owner} }

func TestCanProperties(t *testing.T) {
	open := &Course{OwnerID: Str(teacher.ID), Visibility: "open"}
	hiddenOwn := &Course{OwnerID: Str(student.ID), Visibility: "hidden"}
	unowned := &Course{OwnerID: nil, Visibility: "restricted"}

	cases := []struct {
		name   string
		actor  Actor
		action string
		res    Resource
		want   bool
	}{
		{"unknown action denies for an admin", admin, "course:nope", course(open), false},
		{"anonymous gets public actions", anon, "instance:setup:status", Resource{}, true},
		{"anonymous is denied everything else", anon, "me:read", SelfContext(AnonymousID), false},
		{"anonymous cannot reach a role action via its own id", anon, "user:list", Resource{}, false},
		// Property 2: omitting the context denies — it never defaults to yes.
		{"self without userId denies", student, "me:read", Resource{}, false},
		{"self about someone else denies", student, "me:read", SelfContext(teacher.ID), false},
		{"course action without course context denies", admin, "course:manage:read", Resource{}, false},
		// §5.1: admin absorbs the learner roles rather than combining.
		{"admin is not a student for catalog reads", Actor{ID: student.ID, Roles: []string{"student", "admin"}}, "course:list", course(open), false},
		{"admin keeps admin powers", Actor{ID: student.ID, Roles: []string{"student", "admin"}}, "user:list", Resource{}, true},
		// Unknown role strings are dropped, not trusted and not fatal.
		{"unknown roles drop to the known ones", Actor{ID: student.ID, Roles: []string{"wizard", "student"}}, "course:list", course(open), true},
		{"unknown roles alone deny", Actor{ID: student.ID, Roles: []string{"wizard"}}, "course:list", course(open), false},
		// Ownership beats visibility (§5's hidden-course self-enroll).
		{"owner reads own hidden course", student, "course:read", course(hiddenOwn), true},
		{"non-owner cannot read a hidden course", student, "course:read", course(&Course{OwnerID: Str(teacher.ID), Visibility: "hidden"}), false},
		{"restricted is listed but not enrollable", student, "course:read", course(unowned), true},
		{"restricted is not enrollable", teacher, "course:enrol", course(unowned), false},
		{"open is enrollable by a student", student, "course:enrol", course(open), true},
		// Leaving is its own action and NOT visibility-gated — joining and
		// leaving are different acts (a member must be able to leave a
		// restricted course; hidden ones 404 at the route before this runs).
		{"a student may leave any named course", student, "course:leave", course(unowned), true},
		{"leaving a hidden course passes policy — the route hides it first", student, "course:leave", course(&Course{OwnerID: Str(teacher.ID), Visibility: "hidden"}), true},
		{"leaving without a course context denies", student, "course:leave", Resource{}, false},
		{"a teacher cannot leave", teacher, "course:leave", course(open), false},
		{"an admin cannot leave", admin, "course:leave", course(open), false},
		// Admin override needs a NAMED course; unowned is its own scope.
		{"admin manages any named course", admin, "course:manage:read", course(open), true},
		{"admin creates a course invite for any named course", admin, "invite:course:create", course(open), true},
		{"admin without course context cannot create a course invite", admin, "invite:course:create", Resource{}, false},
		{"admin does not sync a teacher's course", admin, "course:sync", course(open), false},
		{"admin syncs the instance's unowned content", admin, "course:sync", course(unowned), true},
		// §12 budget cell.
		{"teacher with no budget cannot invite to the platform", teacher, "invite:platform:create", Resource{}, false},
		{"teacher with zero budget cannot invite to the platform", teacher, "invite:platform:create", Resource{BudgetRemaining: f64(0)}, false},
		{"teacher with budget can invite to the platform", teacher, "invite:platform:create", Resource{BudgetRemaining: f64(1)}, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Can(c.actor, c.action, c.res); got != c.want {
				t.Errorf("Can(%v, %q) = %v, want %v", c.actor.ID[:8], c.action, got, c.want)
			}
		})
	}
}

func f64(v float64) *float64 { return &v }
