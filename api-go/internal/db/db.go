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

	"github.com/jackc/pgx/v5/pgxpool"
)

type Pool = pgxpool.Pool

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
