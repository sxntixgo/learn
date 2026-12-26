package migrate

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
)

// Migration 0024 on an instance as it was before it: an operator account with
// its linked learner account, a teacher, courses of every kind.
func TestUsersAndAdminsMigration(t *testing.T) {
	url := testDatabaseURL(t)
	resetSchema(t, url)
	ctx := context.Background()

	before := fstest.MapFS{}
	names, err := fs.Glob(Embedded(), "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if name < "0024" {
			body, err := fs.ReadFile(Embedded(), name)
			if err != nil {
				t.Fatal(err)
			}
			before[name] = &fstest.MapFile{Data: body}
		}
	}
	if _, err := Run(ctx, url, before); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `
	  insert into users (email, handle) values ('ada@example.com', 'ada'), ('tom@example.com', 'tom'), ('sam@example.com', 'sam');
	  insert into users (email, handle, operator_for) select 'ops@example.com', 'ops', id from users where handle = 'ada';
	  insert into user_roles (user_id, role) select id, r from users, unnest(case handle
	    when 'ops' then array['admin'] when 'tom' then array['teacher', 'student'] else array['student'] end) r where handle is not null;
	  insert into sessions (id, user_id, data, created_at, last_seen, expires_at)
	    select 'a-session', id::text, '', now(), now(), now() + interval '1 day' from users where handle = 'ops';
	  insert into courses (slug, title, owner_id, visibility) values
	    ('toms', 'Tom''s', (select id from users where handle = 'tom'), 'open'),
	    ('opss', 'Ops''s', (select id from users where handle = 'ops'), 'hidden'),
	    ('nobodys', 'Nobody''s', null, 'restricted');
	  insert into enrollments (user_id, course_id, status)
	    select u.id, c.id, s.status from (values ('ada', 'toms', 'active'), ('sam', 'toms', 'withdrawn'), ('sam', 'opss', 'invited')) s(handle, slug, status)
	    join users u on u.handle = s.handle join courses c on c.slug = s.slug;
	  insert into badges (slug, title, source, criteria, created_by) values ('b', 'B', 'admin', '{}', (select id from users where handle = 'ops'));
	  insert into activity_events (user_id, type, meta) select id, 'lesson_completed', '{}' from users where handle in ('ada', 'ops');`); err != nil {
		t.Fatal(err)
	}

	if _, err := Run(ctx, url, nil); err != nil {
		t.Fatal(err)
	}

	for question, want := range map[string]string{
		`select string_agg(handle || ' ' || role || ' ' || status, ', ' order by handle) from users where handle is not null`:                                                        "ada admin active, sam user active, tom user active",
		`select string_agg(c.slug || ' ' || u.handle, ', ' order by c.slug) from courses c join users u on u.id = c.owner_id`:                                                        "nobodys ada, opss ada, toms tom",
		`select string_agg(u.handle || ' ' || c.slug, ', ' order by u.handle, c.slug) from readable_courses r join users u on u.id = r.user_id join courses c on c.id = r.course_id`: "ada nobodys, ada opss, ada toms, tom toms",
		`select u.handle from badges b join users u on u.id = b.created_by`:                                                                                                          "ada",
		`select count(*)::text from sessions`:        "0",
		`select count(*)::text from activity_events`: "1",
		`select open::text from registration`:        "true",
	} {
		var got string
		if err := conn.QueryRow(ctx, question).Scan(&got); err != nil || got != want {
			t.Errorf("%s\n got %q (%v)\nwant %q", question, got, err, want)
		}
	}
}
