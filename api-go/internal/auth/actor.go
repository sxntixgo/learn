package auth

import (
	"net/http"
	"time"

	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// ResolveActor is actor.ts's resolveActor: the access-token cookie becomes a
// policy.Actor, and a request with no token, an expired one or a forged one
// gets the ANONYMOUS actor — never a bypass, never a nil a handler has to
// remember to check. Fastify runs this as an onRequest hook; Go handlers call
// it themselves at the top (there is no middleware chain here), and nothing
// downstream branches on WHY verification failed.
func ResolveActor(r *http.Request, keys *Keys) policy.Actor {
	c, err := r.Cookie(AccessCookie)
	if err != nil || c.Value == "" {
		return anonymousActor()
	}
	claims, ok := VerifyAccessToken(c.Value, keys, time.Now().Unix())
	if !ok {
		return anonymousActor()
	}
	return policy.Actor{ID: claims.Sub, Roles: claims.Roles}
}

func anonymousActor() policy.Actor {
	return policy.Actor{ID: policy.AnonymousID, Anonymous: true}
}
