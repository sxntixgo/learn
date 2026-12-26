package policy

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

type matrixFile struct {
	Actions map[string]struct {
		User  string `json:"user"`
		Admin string `json:"admin"`
	} `json:"actions"`
	Public []string `json:"public"`
}

func loadMatrix(t *testing.T) matrixFile {
	t.Helper()
	raw, err := os.ReadFile("testdata/matrix.json")
	if err != nil {
		t.Fatal(err)
	}
	var f matrixFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// The table exists twice so that a cell can't change by accident.
func TestMatrixMatchesItsData(t *testing.T) {
	f := loadMatrix(t)
	for action, want := range f.Actions {
		got, ok := matrix[action]
		if !ok {
			t.Errorf("%q is in matrix.json but not in can.go", action)
			continue
		}
		if got.user.name() != want.User || got.admin.name() != want.Admin {
			t.Errorf("%s: can.go says {%q, %q}, matrix.json {%q, %q}", action, got.user.name(), got.admin.name(), want.User, want.Admin)
		}
	}
	for action := range matrix {
		if _, ok := f.Actions[action]; !ok {
			t.Errorf("%q is in can.go but not in matrix.json", action)
		}
	}
	var public []string
	for a := range publicActions {
		public = append(public, a)
	}
	slices.Sort(public)
	if !slices.Equal(public, f.Public) {
		t.Errorf("public actions: can.go %v, matrix.json %v", public, f.Public)
	}
}

var (
	user  = Actor{ID: "11111111-1111-4111-8111-111111111111", Role: RoleUser}
	other = Actor{ID: "22222222-2222-4222-8222-222222222222", Role: RoleUser}
	admin = Actor{ID: "33333333-3333-4333-8333-333333333333", Role: RoleAdmin}
	anon  = Actor{ID: AnonymousID, Anonymous: true}
)

func course(c Course) Resource { return Resource{Course: &c} }

// Every action against every kind of course and person, for everybody: what a
// cell promises is what Can answers, and an admin never has less than a user.
func TestCanFollowsTheCells(t *testing.T) {
	resources := map[string]Resource{
		"nothing":        {},
		"self":           SelfContext(user.ID),
		"somebody else":  SelfContext(other.ID),
		"own":            course(Course{OwnerID: &user.ID}),
		"own and shared": course(Course{OwnerID: &user.ID, Shared: true}),
		"shared":         course(Course{OwnerID: &other.ID, Shared: true}),
		"not shared":     course(Course{OwnerID: &other.ID}),
		"unowned":        course(Course{}),
		"unowned shared": course(Course{Shared: true}),
	}
	yes := map[string][]string{
		"":              {},
		"Allow":         {"nothing", "self", "somebody else", "own", "own and shared", "shared", "not shared", "unowned", "unowned shared"},
		"Self":          {"self"},
		"OwnCourse":     {"own", "own and shared"},
		"UnownedCourse": {"unowned", "unowned shared"},
		"SharedCourse":  {"shared", "unowned shared"},
		"Readable":      {"own", "own and shared", "shared", "unowned shared"},
	}
	asAdmin := Actor{ID: user.ID, Role: RoleAdmin}
	for action, cells := range loadMatrix(t).Actions {
		for name, res := range resources {
			wantUser := slices.Contains(yes[cells.User], name)
			wantAdmin := wantUser || slices.Contains(yes[cells.Admin], name)
			if got := Can(user, action, res); got != wantUser {
				t.Errorf("a user, %s on %s: %v, want %v", action, name, got, wantUser)
			}
			if got := Can(asAdmin, action, res); got != wantAdmin {
				t.Errorf("an admin, %s on %s: %v, want %v", action, name, got, wantAdmin)
			}
			for _, nobody := range []Actor{{ID: user.ID}, {ID: user.ID, Role: "teacher"}} {
				if Can(nobody, action, res) {
					t.Errorf("the role %q may %s on %s", nobody.Role, action, name)
				}
			}
			// Either signal makes somebody anonymous, whatever their role says.
			for _, a := range []Actor{anon, {ID: AnonymousID, Role: RoleAdmin}, {ID: user.ID, Role: RoleAdmin, Anonymous: true}} {
				if got := Can(a, action, res); got != publicActions[action] {
					t.Errorf("anonymous, %s on %s: %v", action, name, got)
				}
			}
		}
	}
	if Can(admin, "course:nope", course(Course{})) {
		t.Error("an unknown action was allowed")
	}
}

// The rule people rely on: an admin does not see a course that wasn't shared
// with them.
func TestAnAdminDoesNotSeeOtherPeoplesCourses(t *testing.T) {
	theirs := course(Course{OwnerID: &user.ID})
	for _, action := range []string{"course:read", "lesson:read", "course:share", "course:people:read", "course:sync", "submission:grade"} {
		if Can(admin, action, theirs) {
			t.Errorf("an admin may %s on somebody else's course", action)
		}
	}
}
