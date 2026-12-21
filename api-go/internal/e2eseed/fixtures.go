// Package e2eseed is the Go port of tools/src/e2e-seed.ts: it creates the
// fixture data the Playwright suite in e2e/ expects (admin, courses, invites)
// and writes a manifest with the generated identifiers to e2e/.fixtures.json.
// It exists so the webServer seed step needs no Node runtime at all — one
// static binary migrates, seeds and serves.
//
// The fixture IDENTIFIERS are not here: both ports read e2e/fixtures.json,
// supplied with --fixtures (default: that path relative to the working
// directory). Identifiers defined twice have already drifted once in this
// harness's history; one file, two readers.
package e2eseed

import (
	"encoding/json"
	"fmt"
	"os"
)

// Fixtures mirrors the shape of e2e/fixtures.json, which documents every key
// with per-fixture WHY comments on the TypeScript side (e2e/fixtures.ts).
// Unknown JSON keys are ignored on purpose: adding a fixture must never break
// an older binary. Field usage matches seed.go statement for statement.
type Fixtures struct {
	InviteTTLDays      int         `json:"inviteTtlDays"`
	Course             Course      `json:"course"`
	UnownedCourse      NamedCourse `json:"unownedCourse"`
	Degree             Degree      `json:"degree"`
	Issuer             Account     `json:"issuer"`
	AdminPassword      string      `json:"adminPassword"`
	InviteEmail        string      `json:"inviteEmail"`
	A11yInviteEmail    string      `json:"a11yInviteEmail"`
	BurnInviteEmail    string      `json:"burnInviteEmail"`
	ViewportUser       Account     `json:"viewportUser"`
	TeacherUser        Account     `json:"teacherUser"`
	ExerciseModule     ModuleRef   `json:"exerciseModule"`
	ExerciseLessonKey  string      `json:"exerciseLessonKey"`
	DeletableUser      Account     `json:"deletableUser"`
	AvatarUser         Account     `json:"avatarUser"`
	PasswordUser       Account     `json:"passwordUser"`
	PasswordAdmin      Account     `json:"passwordAdmin"`
	SessionUser        Account     `json:"sessionUser"`
	FeedUser           Account     `json:"feedUser"`
	HomeUser           Account     `json:"homeUser"`
	LessonMarkdown     string      `json:"lessonMarkdown"`
	LessonSourcePath   string      `json:"lessonSourcePath"`
	ExerciseMarkdown   string      `json:"exerciseMarkdown"`
	ExerciseSourcePath string      `json:"exerciseSourcePath"`
}

// Account is one fixture person. The issuer has no password of its own (it
// signs in with AdminPassword), so that field simply stays zero there.
type Account struct {
	Email       string `json:"email"`
	Handle      string `json:"handle"`
	Password    string `json:"password"`
	DisplayName string `json:"displayName"`
}

type Course struct {
	Slug        string `json:"slug"`
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle"`
	Tag         string `json:"tag"`
	ModuleKey   string `json:"moduleKey"`
	ModuleTitle string `json:"moduleTitle"`
	LessonKey   string `json:"lessonKey"`
}

type NamedCourse struct {
	Slug     string `json:"slug"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
}

type Degree struct {
	Slug        string `json:"slug"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type ModuleRef struct {
	Key   string `json:"key"`
	Title string `json:"title"`
}

// LoadFixtures reads and decodes the fixture file. The path is exactly as
// given (Playwright's webServer, the npm scripts and
// testdata/compare_e2e_seed.sh all run from the repo root, where the default
// resolves).
func LoadFixtures(path string) (*Fixtures, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading fixtures: %w", err)
	}
	var f Fixtures
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	return &f, nil
}
