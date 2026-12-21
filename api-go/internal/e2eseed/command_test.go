package e2eseed

import (
	"bytes"
	"strings"
	"testing"
)

// These tests are deliberately offline: the guard exists precisely so that
// running against the wrong database is refused BEFORE anything connects, so
// asserting it needs no server — and if a future refactor makes the refusal
// require a live connection, these fail. That regression is the point.

func TestCommandRefusesNonTestDatabase(t *testing.T) {
	var stdout, stderr bytes.Buffer
	env := map[string]string{"DATABASE_URL": "postgres://learn:pw@localhost:5432/learn_dev"}
	code := Command(nil, func(k string) string { return env[k] }, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	out := stderr.String()
	for _, want := range []string{`Refusing to run against database "learn_dev"`, "E2E_SEED_ALLOW_NON_TEST_DB"} {
		if !strings.Contains(out, want) {
			t.Errorf("stderr missing %q; got:\n%s", want, out)
		}
	}
}

func TestCommandRequiresDatabaseURL(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Command(nil, func(string) string { return "" }, &stdout, &stderr)
	if code != 1 || strings.TrimSpace(stderr.String()) != "DATABASE_URL is not set" {
		t.Fatalf("code = %d, stderr = %q", code, stderr.String())
	}
}

func TestCommandRejectsArguments(t *testing.T) {
	var stdout, stderr bytes.Buffer
	env := map[string]string{"DATABASE_URL": "postgres://learn:pw@localhost:5432/learn_test"}
	code := Command([]string{"--wat"}, func(k string) string { return env[k] }, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "unknown argument") {
		t.Fatalf("code = %d, stderr = %q", code, stderr.String())
	}
}

// The --fixtures flag: a missing value is refused, and an unreadable file
// fails BEFORE any connection opens (same offline doctrine as the guard).
func TestCommandFixturesFlag(t *testing.T) {
	env := map[string]string{"DATABASE_URL": "postgres://learn:pw@localhost:5432/learn_test"}
	getenv := func(k string) string { return env[k] }

	var stdout, stderr bytes.Buffer
	if code := Command([]string{"--fixtures"}, getenv, &stdout, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), "--fixtures requires a path") {
		t.Fatalf("dangling --fixtures: code = %d, stderr = %q", code, stderr.String())
	}

	for _, args := range [][]string{
		{"--fixtures", "testdata/definitely-not-here.json"},
		{"--fixtures=testdata/definitely-not-here.json"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := Command(args, getenv, &stdout, &stderr); code != 1 ||
			!strings.Contains(stderr.String(), "reading fixtures") {
			t.Fatalf("%v: code = %d, stderr = %q", args, code, stderr.String())
		}
	}
}

// TestRepoFixturesFileLoads replaces the embed-drift test retired with
// go:embed: both ports now read e2e/fixtures.json itself, so what must not
// drift is the STRUCT against that file. Every field seed.go writes into a
// row or the manifest gets pinned to its expected value here.
func TestRepoFixturesFileLoads(t *testing.T) {
	fx, err := LoadFixtures(repoFixtures)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, got, want string }{
		{"course.slug", fx.Course.Slug, "e2e-course"},
		{"course.moduleKey", fx.Course.ModuleKey, "e2e-module"},
		{"course.lessonKey", fx.Course.LessonKey, "e2e-lesson"},
		{"unownedCourse.slug", fx.UnownedCourse.Slug, "e2e-unowned-course"},
		{"degree.slug", fx.Degree.Slug, "e2e-degree"},
		{"issuer.email", fx.Issuer.Email, "e2e-issuer@example.test"},
		{"inviteEmail", fx.InviteEmail, "e2e-student@example.test"},
		{"viewportUser.handle", fx.ViewportUser.Handle, "e2e-viewport"},
		{"teacherUser.displayName", fx.TeacherUser.DisplayName, "E2E Teacher"},
		{"exerciseModule.key", fx.ExerciseModule.Key, "e2e-exercise-module"},
		{"exerciseLessonKey", fx.ExerciseLessonKey, "e2e-exercise-lesson"},
		{"homeUser.email", fx.HomeUser.Email, "e2e-home@example.test"},
		{"lessonSourcePath", fx.LessonSourcePath, "e2e/fixtures/getting-started.md"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
	if fx.InviteTTLDays <= 0 || fx.AdminPassword == "" || fx.LessonMarkdown == "" || fx.ExerciseMarkdown == "" {
		t.Error("inviteTtlDays, adminPassword and both markdown bodies must be present")
	}
}

func TestDatabaseName(t *testing.T) {
	for _, tc := range []struct{ url, want string }{
		{"postgres://learn:pw@localhost:5432/learn_test", "learn_test"},
		{"postgresql://u@h/dbname?sslmode=disable", "dbname"},
	} {
		got, err := databaseName(tc.url)
		if err != nil || got != tc.want {
			t.Errorf("databaseName(%q) = %q, %v; want %q", tc.url, got, err, tc.want)
		}
	}
	if _, err := databaseName("postgres://learn@localhost:5432/"); err == nil {
		t.Error("a connection string with no database must be an error")
	}
}

// TestMarshalManifestMatchesJSONStringify pins that Go's encoder configured
// as marshalManifest configures it produces JSON.stringify(x, null, 2) + "\n"
// byte for byte — the manifest is diffed as text by testdata/compare_e2e_seed.sh.
func TestMarshalManifestMatchesJSONStringify(t *testing.T) {
	m := &Manifest{CourseSlug: "a&b", Invite: inviteRef{Token: "t<1>", AcceptPath: "/invite/t<1>"}}
	got, err := marshalManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "courseSlug": "a&b",
  "lessonSlug": "",
  "unownedCourseSlug": "",
  "invite": {
    "email": "",
    "token": "t<1>",
    "acceptPath": "/invite/t<1>"
  },
`
	if !strings.HasPrefix(string(got), want) {
		t.Errorf("manifest head mismatch.\ngot:\n%s\nwant prefix:\n%s", got, want)
	}
	if !strings.HasSuffix(string(got), "}\n") || strings.Count(string(got), "\n") < 50 {
		t.Errorf("manifest must end with a newline and be fully indented; got %d lines", strings.Count(string(got), "\n"))
	}
}
