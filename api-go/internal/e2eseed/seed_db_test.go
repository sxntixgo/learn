package e2eseed

// The port of the retired Node implementation's describe.sequential block, case
// for case and in the same order. Like that file, these run against a real
// migrated database (the seeder is deliberately destructive — clearAccumulated*
// is part of what it tests), migrate first with the real runner, and clean up
// afterwards through migration 0017's erasure carve-out for exactly the rows
// the afterAll there names. Go runs subtests sequentially without needing a
// flag; vitest needed fileParallelism: false.
//
// The retired Node suite spawned a real process so argv/env handling and the
// guard were exercised; calling Command here exercises the same entry point
// main.go dispatches to (os.Args tail, os.Getenv), with captured writers.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sxntixgo/learn/api-go/internal/migrate"
	"github.com/sxntixgo/learn/api-go/internal/password"
)

// testDatabaseURL derives this package's OWN database from TEST_DATABASE_URL.
// go test runs PACKAGES in parallel (there is no vitest-style fileParallelism
// here), and internal/migrate's tests drop schema public cascade on learn_test
// — which would delete the tables these subtests seed under each other, the
// same shared-DB race the TypeScript suite documents. Same convention as
// content's import_differential_test.go: same server, own database,
// learn_test_e2eseed, created once and reused; only its public schema is ever
// touched. The name still contains "test", so Command's safety guard sees a
// test database exactly as it does for every real caller.
func testDatabaseURL(t *testing.T) string {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skipf("TEST_DATABASE_URL is not set")
	}

	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		t.Fatalf("TEST_DATABASE_URL must be a postgres URL to derive the scratch database from: %q", base)
	}
	name := strings.TrimPrefix(u.Path, "/")
	if name == "" {
		t.Fatalf("TEST_DATABASE_URL has no database name to derive the scratch database from")
	}
	scratch := name + "_e2eseed"

	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connecting to the test server: %v", err)
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, "create database "+pgx.Identifier{scratch}.Sanitize()); err != nil {
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42P04" {
			t.Fatalf("creating scratch database %s: %v", scratch, err)
		}
	}

	u.Path = "/" + scratch
	return u.String()
}

// manifestRef reads back the fields of e2e/.fixtures.json the Node fixture
// interface picks out.
type manifestRef struct {
	CourseSlug string `json:"courseSlug"`
	LessonSlug string `json:"lessonSlug"`
	Invite     struct {
		Email      string `json:"email"`
		Token      string `json:"token"`
		AcceptPath string `json:"acceptPath"`
	} `json:"invite"`
	ViewportUser struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	} `json:"viewportUser"`
}

// seedDir holds the per-run manifest files (E2E_SEED_MANIFEST) so seeding a
// test database never clobbers the real e2e/.fixtures.json.
type seedEnv struct {
	t    *testing.T
	url  string
	dir  string
	name int
}

// repoFixtures is e2e/fixtures.json from the package directory: real callers
// run from the repo root where the default resolves; go test runs here.
var repoFixtures = filepath.Join("..", "..", "..", "e2e", "fixtures.json")

func runSeed(e *seedEnv, extra map[string]string) (stdout, stderr string, code int) {
	e.t.Helper()
	e.name++
	manifest := filepath.Join(e.dir, fmt.Sprintf("fixtures-%d.json", e.name))
	env := map[string]string{"DATABASE_URL": e.url, "E2E_SEED_MANIFEST": manifest}
	for k, v := range extra {
		env[k] = v
	}
	var out, errBuf bytes.Buffer
	args := []string{"--fixtures", repoFixtures}
	code = Command(args, func(k string) string { return env[k] }, &out, &errBuf)
	return out.String(), errBuf.String(), code
}

func readManifest(e *seedEnv) manifestRef {
	e.t.Helper()
	raw, err := os.ReadFile(filepath.Join(e.dir, fmt.Sprintf("fixtures-%d.json", e.name)))
	if err != nil {
		e.t.Fatalf("reading the manifest the seed just wrote: %v", err)
	}
	var m manifestRef
	if err := json.Unmarshal(raw, &m); err != nil {
		e.t.Fatalf("parsing the manifest: %v", err)
	}
	return m
}

func queryRows(e *seedEnv, sql string, args ...any) []map[string]any {
	e.t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e.url)
	if err != nil {
		e.t.Fatalf("connecting to the test database: %v", err)
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		e.t.Fatalf("querying: %v\nsql: %s", err, sql)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			e.t.Fatalf("scanning: %v", err)
		}
		row := map[string]any{}
		for i, fd := range rows.FieldDescriptions() {
			row[string(fd.Name)] = values[i]
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatalf("rows: %v", err)
	}
	return out
}

func mustSeed(e *seedEnv) string {
	e.t.Helper()
	stdout, stderr, code := runSeed(e, nil)
	if code != 0 {
		e.t.Fatalf("e2e-seed exited %d: %s", code, stderr)
	}
	return stdout
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// eraseUsers deletes the accounts at emails through migration 0017's
// app.erasing_user carve-out — the same shape as afterAll in the Node test and
// resetInvitedAccount itself. Accounts before courses: activity_events carries
// an uncascaded course_id FK (the Node file explains what turned CI red).
func eraseUsers(t *testing.T, url string, emails []string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connecting to the test database: %v", err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `select id from users where email = any($1::text[])`, emails)
	if err != nil {
		t.Fatalf("listing accounts: %v", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			t.Fatalf("scanning ids: %v", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`set local app.erasing_user = '%s'`, id)); err != nil {
			t.Fatalf("set local app.erasing_user: %v", err)
		}
		if _, err := tx.Exec(ctx, `delete from users where id = $1`, id); err != nil {
			t.Fatalf("deleting account: %v", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit erasure: %v", err)
	}
}

func TestE2eSeedSeederAgainstTestDatabase(t *testing.T) {
	url := testDatabaseURL(t)
	ctx := context.Background()
	if _, err := migrate.Run(ctx, url, nil); err != nil {
		t.Fatalf("migrating the test database: %v", err)
	}

	e := &seedEnv{t: t, url: url, dir: t.TempDir()}

	// The Node afterAll's cleanup, ported statement for statement (ORDER
	// MATTERS there and so here). Degrees are not deleted: clearAwardableState
	// truncates them on the next seed, exactly as in the Node suite.
	t.Cleanup(func() {
		eraseUsers(t, url, []string{
			"e2e-issuer@example.test", "e2e-student@example.test",
			"e2e-viewport@example.test", "e2e-home@example.test",
		})
		conn, err := pgx.Connect(context.Background(), url)
		if err != nil {
			t.Errorf("cleanup connect: %v", err)
			return
		}
		defer conn.Close(context.Background())
		if _, err := conn.Exec(context.Background(), `delete from courses where slug = 'e2e-course'`); err != nil {
			t.Errorf("cleanup courses: %v", err)
		}
		if _, err := conn.Exec(context.Background(),
			`delete from invites where email = 'e2e-student@example.test'`); err != nil {
			t.Errorf("cleanup invites: %v", err)
		}
	})

	t.Run("creates an open course with a module and the reader lesson", func(t *testing.T) {
		e.t = t
		mustSeed(e)

		rows := queryRows(e, `
        select c.slug as course_slug, c.visibility, m.key as module_key, l.slug as lesson_slug, l.title, l.blocks::text as blocks
          from courses c
          join modules m on m.course_id = c.id
          join lessons l on l.module_id = m.id
         where c.slug = 'e2e-course'
         order by l.slug`)

		var reader map[string]any
		for _, row := range rows {
			if row["lesson_slug"] == "e2e-lesson" {
				reader = row
			}
		}
		if reader == nil {
			t.Fatal("the reader lesson e2e-lesson should exist")
		}
		if got := fmt.Sprint(reader["visibility"]); got != "open" {
			t.Errorf("visibility = %q, want open", got)
		}
		if got := fmt.Sprint(reader["module_key"]); got != "e2e-module" {
			t.Errorf("module_key = %q, want e2e-module", got)
		}
		if got := fmt.Sprint(reader["title"]); got != "Getting started" {
			t.Errorf("title = %q, want Getting started", got)
		}
		var blocks []struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(fmt.Sprint(reader["blocks"])), &blocks); err != nil {
			t.Fatalf("parsing blocks: %v", err)
		}
		wantTypes := []string{"prose", "code", "diagram", "prose"}
		if len(blocks) != len(wantTypes) {
			t.Fatalf("block types = %d blocks, want the reader lesson's %v", len(blocks), wantTypes)
		}
		for i, want := range wantTypes {
			if blocks[i].Type != want {
				t.Errorf("block[%d].type = %q, want %q", i, blocks[i].Type, want)
			}
		}
	})

	t.Run("creates an admin issuer and one pending platform invite for the fixed address", func(t *testing.T) {
		e.t = t
		stdout := mustSeed(e)
		if got := stdout; !contains(got, "e2e-student@example.test") {
			t.Errorf("stdout %q does not mention the invited address", got)
		}

		issuer := queryRows(e, `select r.role from users u join user_roles r on r.user_id = u.id where u.email = 'e2e-issuer@example.test'`)
		if len(issuer) != 1 {
			t.Fatalf("issuer role rows = %d, want exactly 1", len(issuer))
		}
		if got := fmt.Sprint(issuer[0]["role"]); got != "admin" {
			t.Errorf("issuer role = %q, want admin", got)
		}

		pending := queryRows(e, `
        select kind, creates_account, budget_consumed, token_hash
          from invites
         where email = 'e2e-student@example.test' and accepted_at is null and revoked_at is null`)
		if len(pending) != 1 {
			t.Fatalf("pending invite rows = %d, want exactly 1", len(pending))
		}
		if got := fmt.Sprint(pending[0]["kind"]); got != "platform" {
			t.Errorf("kind = %q, want platform", got)
		}
		if v, ok := pending[0]["creates_account"].(bool); !ok || !v {
			t.Errorf("creates_account = %v, want true", pending[0]["creates_account"])
		}
		if v, ok := pending[0]["budget_consumed"].(bool); !ok || v {
			t.Errorf("budget_consumed = %v, want false", pending[0]["budget_consumed"])
		}

		m := readManifest(e)
		if m.Invite.Email != "e2e-student@example.test" {
			t.Errorf("manifest invite.email = %q", m.Invite.Email)
		}
		if hashToken(m.Invite.Token) != fmt.Sprint(pending[0]["token_hash"]) {
			t.Error("the manifest token does not hash to the stored token_hash")
		}
		if m.Invite.AcceptPath != "/invite/"+m.Invite.Token {
			t.Errorf("acceptPath = %q, want /invite/<token>", m.Invite.AcceptPath)
		}
	})

	t.Run("creates an already-registered viewport-spec account that can sign in with the fixture password", func(t *testing.T) {
		e.t = t
		mustSeed(e)
		fx, err := LoadFixtures(repoFixtures)
		if err != nil {
			t.Fatal(err)
		}
		m := readManifest(e)
		if m.ViewportUser.Email != fx.ViewportUser.Email || m.ViewportUser.Password != fx.ViewportUser.Password {
			t.Errorf("manifest viewportUser %+v does not match e2e/fixtures.json", m.ViewportUser)
		}

		users := queryRows(e, `
        select u.id, u.password_hash, r.role
          from users u join user_roles r on r.user_id = u.id
         where u.email = $1`, fx.ViewportUser.Email)
		if len(users) != 1 {
			t.Fatalf("viewport role rows = %d, want exactly 1", len(users))
		}
		hash := fmt.Sprint(users[0]["password_hash"])
		if len(hash) < 11 || hash[:10] != "$argon2id$" {
			t.Errorf("password_hash %q is not an argon2id digest", trunc(hash))
		}
		if got := fmt.Sprint(users[0]["role"]); got != "student" {
			t.Errorf("role = %q, want student", got)
		}
		ok, err := password.Verify(fx.ViewportUser.Password, hash)
		if err != nil || !ok {
			t.Errorf("the fixture password does not verify against the stored hash: ok=%v err=%v", ok, err)
		}
	})

	t.Run("re-seeding does not duplicate the viewport account or its role, and its password keeps working", func(t *testing.T) {
		e.t = t
		mustSeed(e)
		first := readManifest(e)
		mustSeed(e)
		second := readManifest(e)

		if second.ViewportUser != first.ViewportUser {
			t.Errorf("viewportUser changed between seeds: %+v -> %+v", first.ViewportUser, second.ViewportUser)
		}

		users := queryRows(e, `select id from users where email = $1`, first.ViewportUser.Email)
		if len(users) != 1 {
			t.Fatalf("viewport accounts = %d, want exactly 1", len(users))
		}
		roles := queryRows(e, `select role from user_roles where user_id = $1`, users[0]["id"])
		if len(roles) != 1 || fmt.Sprint(roles[0]["role"]) != "student" {
			t.Errorf("viewport roles = %v, want exactly one student", roles)
		}

		hashes := queryRows(e, `select password_hash from users where id = $1`, users[0]["id"])
		ok, err := password.Verify(second.ViewportUser.Password, fmt.Sprint(hashes[0]["password_hash"]))
		if err != nil || !ok {
			t.Errorf("the second run's manifest password does not verify: ok=%v err=%v", ok, err)
		}
	})

	t.Run("re-seeding does not duplicate the course/module/lessons and rotates to a fresh pending invite", func(t *testing.T) {
		e.t = t
		contentIDs := func() (modules, lessons []string) {
			for _, row := range queryRows(e, `
            select m.id from courses c join modules m on m.course_id = c.id
             where c.slug = 'e2e-course' order by m.key`) {
				modules = append(modules, fmt.Sprint(row["id"]))
			}
			for _, row := range queryRows(e, `
            select l.id
              from courses c
              join modules m on m.course_id = c.id
              join lessons l on l.module_id = m.id
             where c.slug = 'e2e-course'
             order by l.slug`) {
				lessons = append(lessons, fmt.Sprint(row["id"]))
			}
			return modules, lessons
		}

		mustSeed(e)
		first := readManifest(e)
		modules1, lessons1 := contentIDs()
		if len(modules1) == 0 || len(lessons1) == 0 {
			t.Fatalf("fixture course has %d modules / %d lessons after the first seed", len(modules1), len(lessons1))
		}

		mustSeed(e)
		second := readManifest(e)

		courses := queryRows(e, `select id from courses where slug = 'e2e-course'`)
		if len(courses) != 1 {
			t.Fatalf("fixture courses = %d, want exactly 1", len(courses))
		}
		modules2, lessons2 := contentIDs()
		if fmt.Sprint(modules2) != fmt.Sprint(modules1) || fmt.Sprint(lessons2) != fmt.Sprint(lessons1) {
			t.Errorf("module/lesson ids changed across seeds: %v/%v -> %v/%v", modules1, lessons1, modules2, lessons2)
		}

		if second.Invite.Token == first.Invite.Token {
			t.Error("the invite token did not rotate on re-seed")
		}
		pending := queryRows(e, `select id from invites where email = 'e2e-student@example.test' and accepted_at is null and revoked_at is null`)
		if len(pending) != 1 {
			t.Fatalf("pending invites = %d, want exactly 1", len(pending))
		}
		// Mirrors the Node assertion (`rows[0]?.revoked_at` not null): the
		// previous run's row is normally GONE — clearAccumulatedAccounts runs
		// `delete from invites` before re-issuing, which is what actually
		// guarantees "at most one pending". If a row for the old token did
		// survive, it must be revoked.
		if revoked := queryRows(e, `select revoked_at from invites where email = 'e2e-student@example.test' and token_hash = $1`, hashToken(first.Invite.Token)); len(revoked) > 0 && revoked[0]["revoked_at"] == nil {
			t.Error("a surviving previous invite was left un-revoked")
		}
	})

	t.Run("resets a previously-registered fixture account back to a pending invite", func(t *testing.T) {
		e.t = t
		mustSeed(e)
		fx, err := LoadFixtures(repoFixtures)
		if err != nil {
			t.Fatal(err)
		}

		registered := queryRows(e,
			`insert into users (email, handle, display_name) values ($1, 'e2e-student', 'E2E Student') returning id`,
			fx.InviteEmail)
		if len(registered) != 1 {
			t.Fatalf("simulating registration failed: %v", registered)
		}
		queryRows(e, `update invites set accepted_at = now() where email = $1 and accepted_at is null and revoked_at is null`, fx.InviteEmail)

		mustSeed(e)

		stillThere := queryRows(e, `select id from users where id = $1`, registered[0]["id"])
		if len(stillThere) != 0 {
			t.Error("the simulated registration was not reset")
		}
		pending := queryRows(e, `select id from invites where email = $1 and accepted_at is null and revoked_at is null`, fx.InviteEmail)
		if len(pending) != 1 {
			t.Errorf("pending invites after the reset = %d, want exactly 1", len(pending))
		}
	})

	t.Run("resets a fixture account even after it has recorded an append-only activity event", func(t *testing.T) {
		e.t = t
		mustSeed(e)
		fx, err := LoadFixtures(repoFixtures)
		if err != nil {
			t.Fatal(err)
		}

		registered := queryRows(e,
			`insert into users (email, handle, display_name) values ($1, 'e2e-student', 'E2E Student') returning id`,
			fx.InviteEmail)
		if len(registered) != 1 {
			t.Fatalf("simulating registration failed: %v", registered)
		}
		queryRows(e, `insert into activity_events (user_id, type) values ($1, 'lesson_completed')`, registered[0]["id"])
		queryRows(e, `update invites set accepted_at = now() where email = $1 and accepted_at is null and revoked_at is null`, fx.InviteEmail)

		mustSeed(e) // must not throw: resetInvitedAccount's carve-out is the whole point

		stillThere := queryRows(e, `select id from users where id = $1`, registered[0]["id"])
		if len(stillThere) != 0 {
			t.Error("the simulated registration was not reset")
		}
		pending := queryRows(e, `select id from invites where email = $1 and accepted_at is null and revoked_at is null`, fx.InviteEmail)
		if len(pending) != 1 {
			t.Errorf("pending invites after the reset = %d, want exactly 1", len(pending))
		}
	})

	t.Run("clears badge definitions left behind by other suites, so the feed stays deterministic", func(t *testing.T) {
		e.t = t
		queryRows(e, `
        insert into badges (slug, title, source, criteria)
        values ('leftover-from-another-suite', 'Leftover', 'admin', $1::jsonb)`,
			`{"kind": "lessons_completed", "count": 1}`)
		if len(queryRows(e, `select 1 from badges`)) == 0 {
			t.Fatal("the leftover badge was not inserted")
		}

		mustSeed(e)

		if badges := queryRows(e, `select slug from badges`); len(badges) != 0 {
			t.Errorf("badges after the seed = %d, want 0", len(badges))
		}
	})

	t.Run("clears accounts accumulated by other suites, so /admin/people stays a known size", func(t *testing.T) {
		e.t = t
		strays := []string{}
		for _, row := range queryRows(e, `select gen_random_uuid()::text as id union all select gen_random_uuid()::text union all select gen_random_uuid()::text`) {
			strays = append(strays, fmt.Sprint(row["id"]))
		}
		if len(strays) != 3 {
			t.Fatalf("deriving stray ids failed: %v", strays)
		}
		for _, id := range strays {
			queryRows(e, `insert into users (id, display_name) values ($1::uuid, 'stray from another suite')`, id)
		}

		mustSeed(e)

		left := queryRows(e, `select id from users where id = any($1::uuid[])`, strays)
		if len(left) != 0 {
			t.Errorf("stray accounts after the seed = %d, want 0", len(left))
		}
		devActor := queryRows(e, `select 1 from users where id = '00000000-0000-0000-0000-000000000001'`)
		if len(devActor) != 1 {
			t.Error("the seeded DEV_ACTOR must survive — migration 0004's rows point at it")
		}
	})

	t.Run("seeds the Home fixture enrolled, unfinished, and with one event to its name", func(t *testing.T) {
		e.t = t
		mustSeed(e)

		rows := queryRows(e, `
        select u.id,
               (select count(*) from enrollments e join courses c on c.id = e.course_id
                 where e.user_id = u.id and c.slug = 'e2e-course') as enrolments,
               (select count(*) from activity_events a
                 where a.user_id = u.id and a.type = 'course_enrolled'
                   and a.occurred_at > now() - interval '1 day') as recent_events,
               (select count(*) from lesson_progress p where p.user_id = u.id) as progress_rows
          from users u
         where u.email = $1`, "e2e-home@example.test")

		if len(rows) != 1 {
			t.Fatalf("home fixture rows = %d, want exactly 1", len(rows))
		}
		counts := [][2]string{
			{"enrolments", fmt.Sprint(rows[0]["enrolments"])},
			{"recent_events", fmt.Sprint(rows[0]["recent_events"])},
			{"progress_rows", fmt.Sprint(rows[0]["progress_rows"])},
		}
		for _, c := range counts {
			want := map[string]string{"enrolments": "1", "recent_events": "1", "progress_rows": "0"}[c[0]]
			if got := trimCount(c[1]); got != want {
				t.Errorf("%s = %q, want %s", c[0], c[1], want)
			}
		}
	})
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && bytes.Contains([]byte(haystack), []byte(needle))
}

// pgx decodes count(*) as int64 already; trimCount guards against a text form.
func trimCount(s string) string {
	for i, c := range s {
		if c < '0' || c > '9' {
			return s[:i]
		}
	}
	return s
}

func trunc(s string) string {
	if len(s) > 40 {
		return s[:40] + "…"
	}
	return s
}
