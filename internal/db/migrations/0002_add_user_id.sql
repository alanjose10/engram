-- Multi-user partitioning (PRD §12 extension point), tracked in
-- DECISIONS.md: user_id scopes a transcript's memory tree for isolation
-- and parallel worker processing; self_role names which speaker in a
-- multi-party transcript is the owner, for fact-attribution relabeling
-- done entirely in application code (internal/worker), not here.
--
-- ADD COLUMN ... NOT NULL with no default only works on an empty table,
-- so `docker compose down -v` is required before this migration runs
-- against any existing local data.

ALTER TABLE transcripts ADD COLUMN user_id TEXT NOT NULL;
ALTER TABLE transcripts ADD COLUMN self_role TEXT;

CREATE INDEX idx_transcripts_user_id ON transcripts (user_id);
