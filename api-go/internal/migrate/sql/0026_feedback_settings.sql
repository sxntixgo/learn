-- Settings, Feedback (gokit feedback.Manager): where the Feedback button sends to, its
-- feedback-only API key and an On/Off switch the server enforces.
--
-- The table is COPIED VERBATIM from gokit's paste-ready DDL —
-- feedback/sqlfeedback.Schema(Postgres, "feedback_settings"). One row (CHECK id = 1);
-- the key lives in key_sealed only as APP_SECRET-sealed ciphertext. FEEDBACK_URL and
-- FEEDBACK_KEY are used until an admin saves.

CREATE TABLE IF NOT EXISTS feedback_settings (
	id integer PRIMARY KEY CHECK (id = 1),
	enabled boolean NOT NULL DEFAULT false,
	url text NOT NULL DEFAULT '',
	key_sealed text,
	updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_by text NOT NULL DEFAULT ''
);
