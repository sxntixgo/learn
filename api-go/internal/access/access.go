// Package access finds a course for somebody. Every route under
// /courses/:courseSlug starts here, so who sees a course is decided once: its
// owner, and the people the owner shared it with (the readable_courses view is
// the same rule for lists).
package access

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// Course is what the routes and the policy need to know about it.
type Course struct {
	ID      string
	Slug    string
	Title   string
	OwnerID *string
	Shared  bool // with the actor
}

// Find returns the course when actor may do action on it (on their own data in
// it, for an action about oneself). A course the actor may not know about
// answers exactly like one that does not exist; one they can read, but not do
// this to, answers 403; and so does everything for somebody not signed in.
func Find(ctx context.Context, q db.Querier, actor policy.Actor, action, slug string) (*Course, error) {
	if !policy.Can(actor, "course:list", policy.Resource{}) {
		return nil, httpx.Refuse(http.StatusForbidden, "Forbidden")
	}
	notFound := httpx.Refuse(http.StatusNotFound, "Course not found: "+slug)
	var c Course
	err := q.QueryRow(ctx, `
      select id, slug, title, owner_id,
             exists (select 1 from enrollments e where e.course_id = c.id and e.user_id = $2 and e.status = 'active')
        from courses c where slug = $1`, slug, actor.ID).Scan(&c.ID, &c.Slug, &c.Title, &c.OwnerID, &c.Shared)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound
	}
	if err != nil {
		return nil, err
	}
	res := policy.Resource{Course: &policy.Course{OwnerID: c.OwnerID, Shared: c.Shared}, UserID: &actor.ID}
	readable, may := policy.Can(actor, "course:read", res), policy.Can(actor, action, res)
	// One's own data says nothing about the course it is in.
	own := policy.Can(actor, action, policy.SelfContext(actor.ID))
	switch {
	case readable && !may:
		return nil, httpx.Refuse(http.StatusForbidden, "Forbidden")
	case !may, own && !readable:
		return nil, notFound
	}
	return &c, nil
}
