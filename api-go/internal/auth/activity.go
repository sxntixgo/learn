package auth

// Settings, Activity (/api/v1/admin/activity): the audit trail for admins —
// sign-ins, sessions, every API change, and (migration 0025) what learn's own
// audit_log records — newest first. The reading and paging are gokit's
// audit.ListHandler; the guard is the same as Users' (account:manage).

import (
	"context"
	"log"
	"net/http"

	"github.com/sxntixgo/gokit/audit"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

const activityPath = "/api/v1/admin/activity"

// RegisterActivity mounts the Activity screen's one request.
func RegisterActivity(rt *httpx.Router, pool *db.Pool, trail audit.Lister) {
	list := audit.ListHandler(trail, func(ctx context.Context, ids []string) map[string]string { return userNames(ctx, pool, ids) })
	rt.GET(activityPath, func(w http.ResponseWriter, r *http.Request) {
		if !policy.Can(ResolveActor(r, pool), "account:manage", policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return
		}
		list.ServeHTTP(w, r)
	})
}

// userNames names people the way Users does: "Name (@handle)", or "@handle".
// A failed lookup only leaves the names out.
func userNames(ctx context.Context, pool *db.Pool, ids []string) map[string]string {
	out := map[string]string{}
	rows, err := pool.Query(ctx, `select id::text, coalesce(display_name || ' (@' || handle || ')', '@' || handle, email, '')
		from users where id::text = any($1)`, ids)
	if err != nil {
		log.Printf("activity: naming users: %v", err)
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if rows.Scan(&id, &name) == nil {
			out[id] = name
		}
	}
	return out
}
