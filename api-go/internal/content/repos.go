package content

// Go port of the retired Node implementation — the content_repos bookkeeping the
// clone-and-import path needs. A local directory import records neither a
// repo row nor a synced_at; only the Node-era import script --url (the clone path,
// not ported) does.

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// ContentRepo mirrors the ContentRepo interface in repos.ts. SyncedAt is kept
// as text because no reader on either side formats it beyond storage; the
// differential test never compares this table's timestamps anyway.
type ContentRepo struct {
	ID       string  `json:"id"`
	URL      string  `json:"url"`
	Label    *string `json:"label"`
	SyncedAt *string `json:"syncedAt"`
}

// UpsertContentRepo registers the repository this import came from, keyed by
// its URL — which is unique enough that two checkouts of one repo share a row.
// The ON CONFLICT update sets url to its own value: a no-op whose only purpose
// is to make `returning id` return on both branches (repos.ts).
func UpsertContentRepo(ctx context.Context, conn *pgx.Conn, url, defaultRef string) (string, error) {
	var id string
	err := conn.QueryRow(ctx,
		`insert into content_repos (url, default_ref) values ($1, $2)
   on conflict (url) do update set url = excluded.url
   returning id`,
		url, defaultRef,
	).Scan(&id)
	return id, err
}

// MarkRepoSynced records that a repo was pulled right now. Kept separate from
// the upsert because a failed pull must not move last_synced_at (repos.ts).
func MarkRepoSynced(ctx context.Context, conn *pgx.Conn, id string) error {
	_, err := conn.Exec(ctx, `update content_repos set last_synced_at = now() where id = $1`, id)
	return err
}
