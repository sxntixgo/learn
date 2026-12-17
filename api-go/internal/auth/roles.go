package auth

import (
	"context"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// ActorWithFreshRoles is roles.ts actorWithFreshRoles: design §13's "role is
// in the token for cheap reads; privileged mutations re-check the database".
// A demoted admin must stop being able to publish or transfer on their still
// valid ~15-minute access token, at the very next request. Anonymous actors
// come back untouched — there is nothing to re-check and the nil uuid matches
// no row; a deleted user simply comes back with no roles.
func ActorWithFreshRoles(ctx context.Context, pool *db.Pool, actor policy.Actor) (policy.Actor, error) {
	if actor.Anonymous {
		return actor, nil
	}
	roles, err := loadRoles(ctx, pool, actor.ID)
	if err != nil {
		return actor, err
	}
	actor.Roles = roles
	return actor, nil
}
