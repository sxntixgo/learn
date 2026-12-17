// Package db opens the pgx pool over DATABASE_URL. Construction is lazy in
// two layers: pgxpool.New parses only, it never dials, and a config that will
// not even parse yields a nil pool with the reason logged — mirroring api's
// lazy getPool(), where a bad DSN surfaces on first query, not at boot. The
// health endpoint must answer while the database is down (design: "the health
// endpoint is what an operator needs in order to diagnose it"), so nothing
// here may abort startup.
package db

import (
	"context"
	"log"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Pool = pgxpool.Pool

// Querier is the subset of *pgxpool.Pool that pgx.Tx also satisfies: anything
// taking it runs equally on the pool or inside a caller's transaction, which
// is how api's pg.Pool | pg.PoolClient parameter positions port.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// New parses the connection string without dialing. On a parse failure it
// logs and returns nil; callers must tolerate a nil pool until their first
// query would have failed anyway.
func New(databaseURL string) *Pool {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		log.Printf("DATABASE_URL could not be parsed: %v", err)
		return nil
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		log.Printf("database pool could not be created: %v", err)
		return nil
	}
	return pool
}
