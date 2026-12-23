-- Sessions and audit trail (gokit v0.2.0), replacing JWT + refresh tokens.
--
-- The two tables below are COPIED VERBATIM from gokit's documented,
-- paste-ready DDL — session/sqlstore.Schema(Postgres, "sessions") and
-- audit/sqlaudit.Schema(Postgres, "audit_events"). auth's conformance test
-- (sessionstore_conformance_test.go) fails if this file drifts from their
-- Schema() output. Store methods never create tables; this migration is the
-- only place they are defined.
--
--   sessions      Server-side login sessions keyed by the SHA-256 hash of the
--                 cookie token, with idle (30d) and absolute (90d) expiry —
--                 what refresh_tokens + learn_at used to encode, now without
--                 bearer tokens or rotation ceremonies.
--   audit_events  Who did what, from sign-ins to deletions; pruned by the
--                 hourly sweep at 180 days (see cmd/learn-api/main.go).

CREATE TABLE IF NOT EXISTS sessions (
	id text PRIMARY KEY,
	user_id text NOT NULL,
	device text NOT NULL DEFAULT '',
	data bytea,
	created_at timestamptz NOT NULL,
	last_seen timestamptz NOT NULL,
	expires_at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS sessions_user_id_idx ON sessions (user_id);
CREATE INDEX IF NOT EXISTS sessions_expires_at_idx ON sessions (expires_at);

CREATE TABLE IF NOT EXISTS audit_events (
	time timestamptz NOT NULL,
	type text NOT NULL,
	user_id text NOT NULL DEFAULT '',
	login text NOT NULL DEFAULT '',
	method text NOT NULL DEFAULT '',
	session_id text NOT NULL DEFAULT '',
	ip text NOT NULL DEFAULT '',
	user_agent text NOT NULL DEFAULT '',
	reason text NOT NULL DEFAULT '',
	action text NOT NULL DEFAULT '',
	target text NOT NULL DEFAULT '',
	route text NOT NULL DEFAULT '',
	status integer NOT NULL DEFAULT 0,
	detail text
);

CREATE INDEX IF NOT EXISTS audit_events_user_time_idx ON audit_events (user_id, time);
CREATE INDEX IF NOT EXISTS audit_events_target_time_idx ON audit_events (target, time);
CREATE INDEX IF NOT EXISTS audit_events_time_idx ON audit_events (time);

-- The JWT era is over: sessions are server-side state now, so the rotating
-- refresh-token families (and their reuse-detection rows) have no reader.
drop table if exists refresh_tokens;
