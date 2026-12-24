package auth

// gokit's session and audit stores are only real against the database this
// binary will use: these run sessiontest.Conformance and audittest.Conformance
// over sqlstore/sqlaudit tables created by the REAL migration runner on a
// migrated scratch database (same convention as e2eseed/seed_db_test.go: same
// server, own database, name contains "test"). They also pin that migration
// 0021 copied gokit's DDL verbatim — Schema() is documented as paste-ready,
// and a hand-retyped column is exactly the drift these tests exist to catch.

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	pgxstdlib "github.com/jackc/pgx/v5/stdlib"
	"github.com/sxntixgo/gokit/audit/audittest"
	"github.com/sxntixgo/gokit/audit/sqlaudit"
	"github.com/sxntixgo/gokit/session"
	"github.com/sxntixgo/gokit/session/sessiontest"
	"github.com/sxntixgo/gokit/session/sqlstore"
	"github.com/sxntixgo/gokit/ssoconfig"
	"github.com/sxntixgo/gokit/ssoconfig/sqlsso"
	"github.com/sxntixgo/gokit/ssoconfig/ssotest"

	"github.com/sxntixgo/learn/api-go/internal/db"
	"github.com/sxntixgo/learn/api-go/internal/migrate"
)

// conformanceDatabase returns a freshly-migrated scratch database URL, built
// by the same runner `learn-api migrate` uses so the tables under test are the
// ones production gets.
func conformanceDatabase(t *testing.T) string {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skipf("TEST_DATABASE_URL is not set")
	}

	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		t.Fatalf("TEST_DATABASE_URL must be a postgres URL to derive the scratch database from: %q", base)
	}
	name := strings.TrimPrefix(u.Path, "/")
	if name == "" {
		t.Fatalf("TEST_DATABASE_URL has no database name to derive the scratch database from")
	}
	scratch := name + "_authsessions"

	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("connecting to the test server: %v", err)
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, "create database "+pgx.Identifier{scratch}.Sanitize()); err != nil {
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42P04" {
			t.Fatalf("creating scratch database %s: %v", scratch, err)
		}
	}
	u.Path = "/" + scratch
	url := u.String()

	// Start from an empty public schema every run (a crashed earlier run can
	// leave the database behind): the conformance suites and the drift check
	// below both assume nothing predates the migrations. This resets the
	// SCRATCH database — doing it on the base connection would wipe learn_test
	// out from under every other package, which runs in parallel.
	scratchConn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connecting to scratch database %s: %v", scratch, err)
	}
	defer scratchConn.Close(ctx)
	if _, err := scratchConn.Exec(ctx, "drop schema if exists public cascade"); err != nil {
		t.Fatalf("dropping schema public: %v", err)
	}
	if _, err := scratchConn.Exec(ctx, "create schema public"); err != nil {
		t.Fatalf("creating schema public: %v", err)
	}
	if _, err := migrate.Run(ctx, url, nil); err != nil {
		t.Fatalf("migrating scratch database: %v", err)
	}
	return url
}

// TestSessionStoreConformance runs gokit's full store contract against the
// migrated sessions table. Each newStore call wipes the table first, as the
// suite requires ("fresh empty store every call").
func TestSessionStoreConformance(t *testing.T) {
	ctx := context.Background()
	pool := db.New(conformanceDatabase(t))
	defer pool.Close()
	sqlDB := pgxstdlib.OpenDBFromPool(pool)

	sessiontest.Conformance(t, func() session.Store {
		if _, err := sqlDB.ExecContext(ctx, "truncate table sessions"); err != nil {
			t.Fatalf("truncating sessions: %v", err)
		}
		return sqlstore.New(sqlDB, sqlstore.Postgres, "sessions")
	})
}

// TestAuditStoreConformance is the same contract for the audit trail.
func TestAuditStoreConformance(t *testing.T) {
	ctx := context.Background()
	pool := db.New(conformanceDatabase(t))
	defer pool.Close()
	sqlDB := pgxstdlib.OpenDBFromPool(pool)

	audittest.Conformance(t, func() audittest.Store {
		if _, err := sqlDB.ExecContext(ctx, "truncate table audit_events"); err != nil {
			t.Fatalf("truncating audit_events: %v", err)
		}
		return sqlaudit.New(sqlDB, sqlstore.Postgres, "audit_events")
	})
}

// TestMigrationCopiedGokitDDL is the drift guard described above.
func TestMigrationCopiedGokitDDL(t *testing.T) {
	names, err := fs.ReadDir(migrate.Embedded(), ".")
	if err != nil {
		t.Fatalf("reading embedded sql: %v", err)
	}
	var found string
	for _, e := range names {
		if strings.HasPrefix(e.Name(), "0021_") && strings.HasSuffix(e.Name(), ".sql") {
			b, err := fs.ReadFile(migrate.Embedded(), e.Name())
			if err != nil {
				t.Fatalf("reading %s: %v", e.Name(), err)
			}
			found = string(b)
		}
	}
	if found == "" {
		t.Fatalf("no 0021_*.sql migration embeds the gokit schemas")
	}
	for _, want := range []string{
		sqlstore.Schema(sqlstore.Postgres, "sessions"),
		sqlaudit.Schema(sqlstore.Postgres, "audit_events"),
	} {
		if !strings.Contains(found, want) {
			t.Errorf("migration 0021 does not contain gokit's DDL verbatim:\n%s", want)
		}
	}
	if !strings.Contains(found, "drop table if exists refresh_tokens") {
		t.Errorf("migration 0021 must drop the JWT-era refresh_tokens table")
	}
}

// TestSSOStoreConformance runs gokit's ssoconfig store contract against the
// migrated sso_settings table — including that the client secret round-trips
// only through sqlsso's sealing (ssotest.Conformance covers seal-on-save,
// open-on-load and tamper refusal). APP_SECRET here is test-only material.
func TestSSOStoreConformance(t *testing.T) {
	ctx := context.Background()
	pool := db.New(conformanceDatabase(t))
	defer pool.Close()
	sqlDB := pgxstdlib.OpenDBFromPool(pool)

	sealer, err := ssoconfig.NewSealer([]byte(testAppSecret))
	if err != nil {
		t.Fatalf("NewSealer: %v", err)
	}
	ssotest.Conformance(t, func() ssoconfig.Store {
		if _, err := sqlDB.ExecContext(ctx, "truncate table sso_settings"); err != nil {
			t.Fatalf("truncating sso_settings: %v", err)
		}
		return sqlsso.New(sqlDB, sqlstore.Postgres, "sso_settings", sealer)
	})
}

// TestMigrationCopiedSSOConfigDDL is the 0022 half of the drift guard.
func TestMigrationCopiedSSOConfigDDL(t *testing.T) {
	names, err := fs.ReadDir(migrate.Embedded(), ".")
	if err != nil {
		t.Fatalf("reading embedded sql: %v", err)
	}
	var found string
	for _, e := range names {
		if strings.HasPrefix(e.Name(), "0022_") && strings.HasSuffix(e.Name(), ".sql") {
			b, err := fs.ReadFile(migrate.Embedded(), e.Name())
			if err != nil {
				t.Fatalf("reading %s: %v", e.Name(), err)
			}
			found = string(b)
		}
	}
	if found == "" {
		t.Fatalf("no 0022_*.sql migration embeds the sso_settings schema")
	}
	if want := sqlsso.Schema(sqlstore.Postgres, "sso_settings"); !strings.Contains(found, want) {
		t.Errorf("migration 0022 does not contain gokit's DDL verbatim:\n%s", want)
	}
}
