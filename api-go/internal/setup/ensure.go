package setup

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/sxntixgo/learn/api-go/internal/db"
)

// ErrNoStateRow is what a database without migrations reports — the same
// distinction Node's boot makes when it refuses to issue a token.
var ErrNoStateRow = errors.New("instance_state has no row — run migrations before starting the API")

// Ensure is ensureSetupToken: rotate (or leave alone) the first-run token and
// print the banner, once per boot. While unclaimed the token rotates every
// boot because only its hash survives — "restart the container" is the
// operator's recovery path. The banner goes to `log` verbatim; main passes
// something that reaches stdout, as console.log does in Node.
func Ensure(ctx context.Context, pool *db.Pool, log func(line string)) error {
	var bootstrappedAt *time.Time
	err := pool.QueryRow(ctx, `select bootstrapped_at from instance_state where id = 1`).
		Scan(&bootstrappedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNoStateRow
	}
	if err != nil {
		return err
	}
	if bootstrappedAt != nil {
		return nil
	}

	token := GenerateToken()
	// `where bootstrapped_at is null` again: the only thing standing between a
	// boot that races a claim and re-arming a token on an owned instance.
	tag, err := pool.Exec(ctx,
		`update instance_state
		    set setup_token_hash = $1, setup_token_issued_at = now()
		  where id = 1 and bootstrapped_at is null`,
		HashToken(token))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return nil // claimed between the read and this write
	}

	log(Banner(token))
	return nil
}
