package auth

import (
	"log"
	"net/http"

	"github.com/sxntixgo/gokit/session"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// ResolveActor turns a request into a policy.Actor: the gokit session that
// Manager.Middleware left in the context becomes the identity, and the roles
// are read fresh from user_roles. Sessions carry no role claims (unlike the
// JWT they replaced), so this is strictly fresher than the old token path —
// where only privileged mutations re-checked the database via
// ActorWithFreshRoles — and that helper stays in place for those call sites,
// now merely redundant rather than wrong to skip.
//
// A request with no cookie, an unknown or expired one (Middleware drops it),
// or a store failure during the role read gets the ANONYMOUS actor — never a
// bypass, never a nil a handler has to remember to check. The failure is
// logged: refused-by-anonymous and broken-database must be tellable apart by
// whoever reads the log.
func ResolveActor(r *http.Request, pool *db.Pool) policy.Actor {
	s, ok := session.FromContext(r.Context())
	if !ok || s.UserID == "" {
		return anonymousActor()
	}
	roles, err := loadRoles(r.Context(), pool, s.UserID)
	if err != nil {
		log.Printf("auth: loading roles for %s: %v", s.UserID, err)
		return anonymousActor()
	}
	return policy.Actor{ID: s.UserID, Roles: roles}
}

func anonymousActor() policy.Actor {
	return policy.Actor{ID: policy.AnonymousID, Anonymous: true}
}
