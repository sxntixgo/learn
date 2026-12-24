-- In-app single sign-on settings (gokit v0.3.0 ssoconfig).
--
-- The table below is COPIED VERBATIM from gokit's documented, paste-ready
-- DDL — ssoconfig/sqlsso.Schema(Postgres, "sso_settings"). auth's conformance
-- test (ssosettings_conformance_test.go) fails if this file drifts from its
-- Schema() output. Store methods never create tables; this migration is the
-- only place it is defined.
--
--   sso_settings  The one row an admin edits on /admin/sso: which OIDC issuer
--                 to trust, which client, what the button says. Exactly one
--                 row can exist (CHECK id = 1); the client secret lives in
--                 client_secret_sealed only as APP_SECRET-sealed ciphertext —
--                 plaintext never reaches this table (sqlsso seals beneath
--                 the Store). When OIDC_ISSUER configures SSO from the
--                 environment, that wins and this row is read-only history.

CREATE TABLE IF NOT EXISTS sso_settings (
	id integer PRIMARY KEY CHECK (id = 1),
	enabled boolean NOT NULL DEFAULT false,
	issuer text NOT NULL DEFAULT '',
	client_id text NOT NULL DEFAULT '',
	client_secret_sealed text,
	button_label text NOT NULL DEFAULT '',
	scopes text NOT NULL DEFAULT '',
	updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_by text NOT NULL DEFAULT ''
);
