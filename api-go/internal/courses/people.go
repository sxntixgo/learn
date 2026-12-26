package courses

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/access"
	"github.com/sxntixgo/learn/api-go/internal/auth"
	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
)

// Sharing: the owner names somebody by their username, the course is on that
// person's list at once, and they may leave it. A share is an active row in
// enrollments.

type person struct {
	ID               string    `json:"id"`
	Handle           string    `json:"handle"`
	DisplayName      *string   `json:"displayName"`
	Since            time.Time `json:"since"`
	CompletedLessons int       `json:"completedLessons"`
	TotalLessons     int       `json:"totalLessons"`
}

const peopleSQL = `
  select u.id::text, coalesce(u.handle, ''), u.display_name, e.enrolled_at,
         count(*) filter (where lp.state = 'complete')::int,
         count(l.id)::int
    from enrollments e
    join users u on u.id = e.user_id
    join courses c on c.id = e.course_id
    left join (lessons l join modules m on m.id = l.module_id and m.archived_at is null)
           on l.course_id = c.id and l.archived_at is null
    left join lesson_progress lp on lp.lesson_id = l.id and lp.user_id = u.id
   where e.course_id = $1 and e.status = 'active' and e.user_id is distinct from c.owner_id
   group by u.id, e.enrolled_at
   order by lower(coalesce(u.display_name, u.handle)), u.id`

func writePeople(w http.ResponseWriter, r *http.Request, pool *db.Pool, status int, courseID string) error {
	rows, err := pool.Query(r.Context(), peopleSQL, courseID)
	if err != nil {
		return err
	}
	people, err := pgx.CollectRows(rows, pgx.RowToStructByPos[person])
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, status, people)
	return nil
}

func peopleHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	c, err := access.Find(r.Context(), pool, auth.ResolveActor(r, pool), "course:people:read", httpx.Param(r, "courseSlug"))
	if err != nil {
		return err
	}
	return writePeople(w, r, pool, http.StatusOK, c.ID)
}

func shareHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	c, err := access.Find(r.Context(), pool, actor, "course:share", httpx.Param(r, "courseSlug"))
	if err != nil {
		return err
	}
	who, err := namedPerson(r, pool, "username")
	if err != nil {
		return err
	}
	if who.ID == actor.ID {
		return httpx.Refuse(http.StatusBadRequest, "This course is yours already.")
	}
	if err := enrol(r.Context(), pool, c.ID, who.ID); err != nil {
		return err
	}
	if err := insertAudit(r.Context(), pool, actor.ID, "course.shared", c.Slug, auditMeta{To: &who.ID, CourseID: c.ID}); err != nil {
		return err
	}
	return writePeople(w, r, pool, http.StatusOK, c.ID)
}

func unshareHandler(pool *db.Pool, w http.ResponseWriter, r *http.Request) error {
	actor := auth.ResolveActor(r, pool)
	c, err := access.Find(r.Context(), pool, actor, "course:share", httpx.Param(r, "courseSlug"))
	if err != nil {
		return err
	}
	userID := httpx.Param(r, "userId")
	removed, err := withdraw(r.Context(), pool, c.ID, userID)
	if err != nil {
		return err
	}
	if removed {
		if err := insertAudit(r.Context(), pool, actor.ID, "course.unshared", c.Slug, auditMeta{From: &userID, CourseID: c.ID}); err != nil {
			return err
		}
	}
	return writePeople(w, r, pool, http.StatusOK, c.ID)
}

type named struct{ ID, Handle string }

// namedPerson finds the active account whose username is in the body's field.
func namedPerson(r *http.Request, pool *db.Pool, field string) (named, error) {
	body, _ := httpx.BodyOf(r).Value.(map[string]any)
	name, _ := body[field].(string)
	name = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "@"))
	if name == "" {
		return named{}, httpx.Refuse(http.StatusBadRequest, field+" must be the username of an account.")
	}
	var p named
	err := pool.QueryRow(r.Context(), `select id, handle from users where handle = $1 and status = 'active'`, name).Scan(&p.ID, &p.Handle)
	if errors.Is(err, pgx.ErrNoRows) {
		return named{}, httpx.Refuse(http.StatusNotFound, "There is no user called "+name+".")
	}
	return p, err
}

func enrol(ctx context.Context, q db.Querier, courseID, userID string) error {
	_, err := q.Exec(ctx, `
      insert into enrollments (user_id, course_id, status) values ($1, $2, 'active')
      on conflict (user_id, course_id) do update set status = 'active', updated_at = now()`, userID, courseID)
	return err
}

// withdraw compares the id as text: it may come from a URL.
func withdraw(ctx context.Context, q db.Querier, courseID, userID string) (bool, error) {
	tag, err := q.Exec(ctx, `
      update enrollments set status = 'withdrawn', updated_at = now()
       where user_id::text = $1 and course_id = $2 and status = 'active'`, userID, courseID)
	return tag.RowsAffected() > 0, err
}
