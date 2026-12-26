package content_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/content"
	"github.com/sxntixgo/learn/api-go/internal/migrate"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// The whole way in: course directories on disk, `learn-api import`, and the
// rows of a real database of its own.

type library struct {
	t     *testing.T
	dir   string
	dbURL string
	conn  *pgx.Conn
}

func newLibrary(t *testing.T) *library {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("learn_import_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "create database "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, "drop database if exists "+name+" with (force)")
		_ = admin.Close(ctx)
	})
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	l := &library{t: t, dir: t.TempDir(), dbURL: u.String()}
	if _, err := migrate.Run(ctx, l.dbURL, nil); err != nil {
		t.Fatal(err)
	}
	if l.conn, err = pgx.Connect(ctx, l.dbURL); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.conn.Close(ctx) })
	return l
}

func (l *library) write(path, text string) {
	l.t.Helper()
	full := filepath.Join(l.dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		l.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		l.t.Fatal(err)
	}
}

// load runs the command over the library's course and returns its exit code and
// everything it printed.
func (l *library) load(args ...string) (int, string) {
	l.t.Helper()
	var out strings.Builder
	env := func(string) string { return l.dbURL }
	return content.Command(append(args, l.dir), env, &out, &out), out.String()
}

func (l *library) mustLoad(want ...string) {
	l.t.Helper()
	code, out := l.load()
	if code != 0 {
		l.t.Fatalf("import failed:\n%s", out)
	}
	for _, line := range want {
		if !strings.Contains(strings.Join(strings.Fields(out), " "), line) {
			l.t.Errorf("no %q in:\n%s", line, out)
		}
	}
}

// one reads a single text value.
func (l *library) one(sql string, args ...any) string {
	l.t.Helper()
	var v string
	if err := l.conn.QueryRow(context.Background(), "select coalesce(("+sql+")::text, '-')", args...).Scan(&v); err != nil {
		l.t.Fatal(err)
	}
	return v
}

func (l *library) want(label, got, want string) {
	l.t.Helper()
	if got != want {
		l.t.Errorf("%s: %q, want %q", label, got, want)
	}
}

const manifest = `schema: 1
slug: knots
title: Knots
tracks:
  - { id: rope, name: Rope work, hue: teal }
degrees:
  - { slug: sailor, title: Sailor, required: [knots] }
badges:
  - { slug: first-knot, title: First knot, criteria: { type: lessons_completed, count: 1 } }
modules:
  - id: basics
    title: Basics
    lessons: [modules/bowline.md, modules/reef.md]
`

func (l *library) knots() {
	l.write("course.yaml", manifest)
	l.write("modules/bowline.md", "# Bowline\n\nA loop that holds.\n")
	l.write("modules/reef.md", "# Reef knot\n\nJoins two ropes.\n")
}

func TestImportWritesACourseAndThenOnlyWhatChanged(t *testing.T) {
	l := newLibrary(t)
	l.knots()
	l.mustLoad("courses 1 created", "tracks 1 created", "modules 1 created", "lessons 2 created", "degrees 1 created", "badges 1 created")
	l.want("the lesson", l.one("select title from lessons where slug = 'basics-bowline'"), "Bowline")
	l.want("the badge's source", l.one("select source from badges where slug = 'first-knot'"), "git")
	l.want("the run", l.one("select status from import_runs"), "success")

	l.mustLoad("courses 0 created, 0 updated, 1 skipped", "lessons 0 created, 0 updated, 2 skipped", "degrees 0 created, 0 updated, 1 skipped", "badges 0 created, 0 updated, 1 skipped")

	// A lesson keeps its row, and so everyone's progress in it, when its text changes.
	before := l.one("select id from lessons where slug = 'basics-bowline'")
	l.write("modules/bowline.md", "# The bowline\n\nA loop that holds, and comes undone.\n")
	l.write("course.yaml", strings.NewReplacer("title: Sailor", "title: Able sailor", "title: First knot", "title: Your first knot", "name: Rope work", "name: Ropes", "title: Basics", "title: The basics").Replace(manifest))
	l.mustLoad("tracks 0 created, 1 updated", "modules 0 created, 1 updated", "lessons 0 created, 1 updated, 1 skipped", "degrees 0 created, 1 updated", "badges 0 created, 1 updated")
	l.want("the lesson's id", l.one("select id from lessons where slug = 'basics-bowline'"), before)
	l.want("the new title", l.one("select title from lessons where id = $1::uuid", before), "The bowline")
}

func TestImportArchivesWhatLeftAndBringsItBack(t *testing.T) {
	l := newLibrary(t)
	l.knots()
	l.mustLoad()
	reef := l.one("select id from lessons where slug = 'basics-reef'")

	l.write("course.yaml", strings.Replace(manifest, ", modules/reef.md", "", 1))
	l.mustLoad("lessons 0 created, 0 updated, 1 skipped, 1 archived")
	l.want("archived", l.one("select archived_at is not null from lessons where id = $1::uuid", reef), "true")

	l.write("course.yaml", manifest)
	l.mustLoad()
	l.want("back, the same row", l.one("select id from lessons where lesson_key like '%reef%' and archived_at is null"), reef)
}

func TestImportLeavesTheOldVersionWhenTheNewOneIsRefused(t *testing.T) {
	for name, change := range map[string]struct{ find, replace, says string }{
		"the manifest breaks the schema":  {"hue: teal", "hue: pink", "nothing was imported"},
		"a lesson is missing":             {"modules/reef.md", "modules/sheet-bend.md", "nothing was imported"},
		"a lesson is listed twice":        {"modules/reef.md", "modules/bowline.md", "duplicate lesson identity"},
		"a module is listed twice":        {"badges:", "badges: #", "declared twice"},
		"a lesson names an unknown track": {"modules/reef.md", "modules/lost.md", `track "nets" is not declared in course.yaml (declared tracks: rope)`},
		"a rubric names an unknown track": {"modules/reef.md", "modules/graded.md", `names track "nets" which is not declared`},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLibrary(t)
			l.knots()
			l.mustLoad()
			l.write("modules/lost.md", "---\ntrack: nets\n---\n# Lost\n\nText.\n")
			l.write("modules/graded.md", "# Graded\n\nText.\n\n```rubric\ncriteria:\n  - { name: Neat, max: 3, track: nets }\n```\n")
			if name == "a module is listed twice" {
				l.write("course.yaml", manifest+"  - id: basics\n    title: Again\n    lessons: [modules/lost.md]\n")
				code, out := l.load()
				if code != 1 || !strings.Contains(out, change.says) {
					t.Errorf("exit %d, want 1 and %q in:\n%s", code, change.says, out)
				}
				return
			}
			l.write("course.yaml", strings.Replace(strings.Replace(manifest, "title: Knots", "title: Broken", 1), change.find, change.replace, 1))
			code, out := l.load("--commit", "abc123")
			if code != 1 || !strings.Contains(out, change.says) {
				t.Errorf("exit %d, want 1 and %q in:\n%s", code, change.says, out)
			}
			l.want("the course", l.one("select title from courses where slug = 'knots'"), "Knots")
			l.want("its lessons", l.one("select count(*) from lessons where archived_at is null"), "2")
		})
	}
}

func TestImportKeepsElectivesAndTheCourseOfABadge(t *testing.T) {
	l := newLibrary(t)
	l.knots()
	l.write("course.yaml", strings.NewReplacer(
		"required: [knots] }", "required: [knots], electives: { choose: 1, from: [sails, splices] } }",
		"title: First knot,", "title: First knot, course: knots,",
		"badges:\n", "badges:\n  - { slug: elsewhere, title: Elsewhere, course: not-here, criteria: { type: lessons_completed, count: 1 } }\n",
	).Replace(manifest))
	l.mustLoad("badges 2 created")
	l.want("the electives", l.one("select electives_choose || ' of ' || array_to_string(electives_from, ',') from degrees"), "1 of sails,splices")
	l.want("the badge's course", l.one("select c.slug from badges b join courses c on c.id = b.course_id where b.slug = 'first-knot'"), "knots")
	l.want("a course not here yet", l.one("select course_id from badges where slug = 'elsewhere'"), "-")
	l.mustLoad("degrees 0 created, 0 updated, 1 skipped", "badges 0 created, 0 updated, 2 skipped")
}

// A badge made in the app belongs to its admin: the import stops, whole, and says so.
func TestImportRefusesToTakeOverAnAdminsBadge(t *testing.T) {
	l := newLibrary(t)
	if _, err := l.conn.Exec(context.Background(),
		`insert into badges (slug, title, source, criteria) values ('first-knot', 'Mine', 'admin', '{"type":"streak_days","days":3}')`); err != nil {
		t.Fatal(err)
	}
	l.knots()
	code, out := l.load("--commit", "abc123")
	if code != 1 || !strings.Contains(out, "first-knot") {
		t.Errorf("exit %d, want 1 and the badge's name in:\n%s", code, out)
	}
	l.want("the badge", l.one("select title from badges where slug = 'first-knot'"), "Mine")
	l.want("the courses", l.one("select count(*) from courses"), "0")
	l.want("the run", l.one("select status || ' ' || commit_sha from import_runs"), "failed abc123")
}

func TestImportCommandAsksForWhatItNeeds(t *testing.T) {
	for _, c := range []struct {
		args []string
		db   string
		says string
	}{
		{nil, "x", "Usage"},
		{[]string{"dir", "--oops"}, "x", "Usage"},
		{[]string{"dir"}, "", "DATABASE_URL is not set"},
	} {
		var out strings.Builder
		if code := content.Command(c.args, func(string) string { return c.db }, &out, &out); code != 1 || !strings.Contains(strings.ToLower(out.String()), strings.ToLower(c.says)) {
			t.Errorf("%v: exit %d, %q", c.args, code, out.String())
		}
	}
}

// Anybody may import: a new course is theirs, and nobody changes a course, a
// degree or a badge of somebody else's by choosing the same name.
func TestImportBelongsToWhoeverDidIt(t *testing.T) {
	l := newLibrary(t)
	ctx := context.Background()
	person := func(handle, role string) *policy.Actor {
		by := &policy.Actor{Role: role}
		if err := l.conn.QueryRow(ctx, "insert into users (email, handle, role) values ($1 || '@example.com', $1, $2) returning id", handle, role).Scan(&by.ID); err != nil {
			t.Fatal(err)
		}
		return by
	}
	repo := func(url string) *string {
		id, err := content.UpsertContentRepo(ctx, l.conn, url, "main")
		if err != nil {
			t.Fatal(err)
		}
		return &id
	}
	load := func(by *policy.Actor, repo *string) error {
		t.Helper()
		course, err := content.LoadCourse(l.dir)
		if err != nil {
			t.Fatal(err)
		}
		_, err = content.ImportCourse(ctx, l.conn, course, content.ImportOptions{RepoID: repo, By: by})
		return err
	}
	refused := func(what string, err error, says string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want a refusal with %q", what, err, says)
		}
	}
	ann, bob, admin := person("ann", "user"), person("bob", "user"), person("ada", "admin")
	anns, bobs := repo("https://git.example/ann"), repo("https://git.example/bob")

	l.knots()
	if err := load(ann, anns); err != nil {
		t.Fatal(err)
	}
	owner := "select u.handle from courses c join users u on u.id = c.owner_id where c.slug = $1"
	l.want("the owner", l.one(owner, "knots"), "ann")
	l.want("who ran it", l.one("select u.handle from import_runs r join users u on u.id = r.started_by"), "ann")
	if err := load(ann, anns); err != nil {
		t.Errorf("the owner updates it: %v", err)
	}
	refused("somebody else's course", load(bob, bobs), "not yours")
	refused("somebody else's course, as an admin", load(admin, bobs), "not yours")

	other := strings.Replace(manifest, "slug: knots", "slug: ropes", 1)
	l.write("course.yaml", other)
	refused("somebody else's degree", load(bob, bobs), `degree "sailor"`)
	l.write("course.yaml", strings.Replace(other, "slug: sailor", "slug: rigger", 1))
	refused("somebody else's badge", load(bob, bobs), `badge "first-knot"`)
	l.want("bob's courses", l.one("select count(*) from courses where slug = 'ropes'"), "0")

	// One nobody owns, from the command line, is an admin's to take up.
	l.write("course.yaml", strings.NewReplacer("slug: knots", "slug: old", "slug: sailor", "slug: old-degree", "slug: first-knot", "slug: old-badge").Replace(manifest))
	l.mustLoad()
	refused("a course nobody owns", load(bob, bobs), "not yours")
	if err := load(admin, bobs); err != nil {
		t.Errorf("an admin updates a course nobody owns: %v", err)
	}
	l.want("its owner", l.one("select count(*) from courses where slug = 'old' and owner_id is null"), "1")
}
