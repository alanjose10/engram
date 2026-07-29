-- Initial schema, from docs/memory-wiki-prd.md §6, with two deliberate
-- deviations:
--   - jobs.status CHECK constraint uses 'completed' instead of the PRD's
--     literal 'done', to match the API-facing status vocabulary in PRD §4
--     exactly (no DB-value-to-API-value translation needed anywhere).
--   - transcripts.idempotency_key's UNIQUE constraint is explicitly named
--     rather than left to Postgres's auto-generated name, since
--     internal/transcripts/store.go's race-recovery code matches on the
--     constraint name and an implicit, convention-derived name would
--     silently stop matching if the column/table were ever renamed.

CREATE TABLE transcripts (
    id               TEXT PRIMARY KEY,            -- ULID, "tr_" prefix
    conversation_id  TEXT,
    occurred_at      TIMESTAMPTZ NOT NULL,
    ingested_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    metadata         JSONB NOT NULL DEFAULT '{}',
    idempotency_key  TEXT CONSTRAINT transcripts_idempotency_key_uniq UNIQUE,
    payload_hash     TEXT,
    message_count    INT NOT NULL DEFAULT 0
);

CREATE TABLE messages (
    transcript_id  TEXT NOT NULL REFERENCES transcripts(id),
    seq            INT  NOT NULL,
    role           TEXT NOT NULL,
    content        TEXT NOT NULL,
    occurred_at    TIMESTAMPTZ,
    PRIMARY KEY (transcript_id, seq)   -- idempotent append + pagination index
);

CREATE TABLE jobs (
    id                 BIGSERIAL PRIMARY KEY,
    transcript_id      TEXT NOT NULL UNIQUE REFERENCES transcripts(id),
    status             TEXT NOT NULL DEFAULT 'pending'
                       CHECK (status IN ('pending','processing','completed',
                                         'completed_with_warnings','failed')),
    attempts           INT NOT NULL DEFAULT 0,
    max_attempts       INT NOT NULL DEFAULT 3,
    next_run_at        TIMESTAMPTZ NOT NULL DEFAULT now(),  -- backoff schedule
    extraction_result  JSONB,        -- crash checkpoint; NULL = not yet extracted
    warnings           JSONB,        -- e.g. facts that landed in ## Unmerged
    files_written      JSONB,        -- memory paths touched; set at completion
    last_error         TEXT,
    locked_at          TIMESTAMPTZ,  -- stale-lock reaping
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_jobs_pending ON jobs (next_run_at) WHERE status = 'pending';
