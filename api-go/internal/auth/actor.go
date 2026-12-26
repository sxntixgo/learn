package auth

import (
	"errors"
	"log"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/sxntixgo/gokit/session"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// ResolveActor turns a request into a policy.Actor: the gokit session that
// Manager.Middleware left in the context becomes the identity, and the role is
// read from the users table every time, so a change counts from the next
// request on.
//
// A request with no cookie, an unknown or expired one (Middleware drops it),
// an account that is not active (or gone), or a store failure during the role
// read gets the ANONYMOUS actor — never a
// bypass, never a nil a handler has to remember to check. The failure is
// logged: refused-by-anonymous and broken-database must be tellable apart by
// whoever reads the log.
func ResolveActor(r *http.Request, pool *db.Pool) policy.Actor {
	s, ok := session.FromContext(r.Context())
	if !ok || s.UserID == "" {
		return anonymousActor()
	}
	var role string
	err := pool.QueryRow(r.Context(), `select role from users where id = $1 and status = 'active'`, s.UserID).Scan(&role)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			log.Printf("auth: loading the role of %s: %v", s.UserID, err)
		}
		return anonymousActor()
	}
	return policy.Actor{ID: s.UserID, Role: role}
}

func anonymousActor() policy.Actor {
	return policy.Actor{ID: policy.AnonymousID, Anonymous: true}
}
