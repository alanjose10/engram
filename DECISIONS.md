# Decisions Log

Key technical decisions made while building engram, with the reasoning
behind them, for later reference. Organized by milestone; append new
entries under the current milestone's heading (add a new heading when a
milestone starts). This is a decisions log, not a status tracker — see
`TASKS.md` for what's done/pending.

---

## M0 — Scaffolding

- **Hand-rolled DB migration runner instead of golang-migrate.** Single
  developer, single Postgres target, no rollback requirement — the
  dependency's main value (down-migrations, multi-engine support) wasn't
  needed. ~30 lines: `go:embed` the `.sql` files, track applied versions in
  a `schema_migrations` table, apply in filename order inside a
  transaction. Lives in `internal/db/migrate.go`.
- **stdlib `net/http.ServeMux` instead of chi.** Go 1.22+'s mux supports
  method matching and wildcard path segments (`GET /memories/{path...}`),
  which was the PRD's stated reason for wanting chi. No router dependency
  needed.
- **stdlib `log/slog` instead of zerolog/zap.** JSON structured logging
  out of the box; no need for a third-party logging library.
- **`_schema.md` stays fully static and code-owned.** Considered making it
  self-evolving (either a live index of the tree, or LLM-editable rules)
  during brainstorming; rejected both for v1 — the fixed top-level
  category schema is an invariant the rest of the design (routing,
  validation, reliability guarantees) depends on. `go:embed`ded in
  `internal/objectstore/schema.md`, rewritten unconditionally on every
  process boot (cheap since it's fully deterministic, and self-healing
  against a stale doc from an older binary version).
- **Concurrent-boot races are real and must be handled, not designed
  around.** `api` and `worker` start concurrently in docker-compose and
  both run the same bootstrap sequence. Found two actual races empirically
  (by running `docker compose up` from a clean state, not by inspection):
  migration runner racing on `CREATE TABLE IF NOT EXISTS` in Postgres's
  own catalog (fixed with a `pg_advisory_lock`), and `EnsureBucket`'s
  `BucketExists`→`MakeBucket` TOCTOU gap (fixed by tolerating MinIO's
  `BucketAlreadyOwnedByYou`/`BucketAlreadyExists` as success). Lesson
  carried forward: don't trust a bootstrap sequence is race-free just
  because it reads clean — verify by actually running it.

---

## M1 — Transcript API

- **Job status vocabulary: DB and API must match exactly.** PRD §4 prose
  used `completed`; the PRD's own §6 DDL used `'done'`. Rather than carry
  a translation function, edited `0001_init.sql`'s CHECK constraint to say
  `'completed'` directly (defensible only because nothing depended on the
  old value yet — no real data, migration not yet shipped). Establishes
  the pattern: when the PRD's prose and DDL disagree, fix the DDL at the
  source rather than paper over it in application code.
- **Cursor (keyset) pagination, not offset/limit, for
  `GET /transcripts/:id/messages`** — explicit user request, overriding
  the PRD's literal query-param example. `OFFSET` forces Postgres to scan
  and discard every skipped row even with an index; `messages`' primary
  key `(transcript_id, seq)` lets `WHERE seq > :cursor ORDER BY seq LIMIT
  :n` ride that index directly. Response carries `next_cursor`/`has_more`/
  `total`.
- **Idempotency hash covers raw request bytes, canonicalized — not the
  parsed domain object.** Canonicalization (generic decode + re-marshal,
  which sorts JSON object keys alphabetically) makes the hash independent
  of incoming key order/whitespace, so semantically-identical retries
  replay instead of spuriously conflicting. Numbers are decoded with
  `json.Decoder.UseNumber()` to avoid a `float64` precision collision
  above 2^53 in client-controlled `metadata`.
  **Explicitly reconsidered and reverted once**: an attempt to instead
  hash the already-*parsed* `CreateInput` (to avoid a second full-body
  JSON decode) was caught live — `CreateInput.OccurredAt` gets
  server-defaulted to `time.Now()` when the client omits it, so two
  identical retries without an explicit `occurred_at` would hash
  differently purely based on arrival time, breaking replay for the
  common case. Reverted to raw-byte hashing; documented directly in
  `internal/transcripts/idempotency.go` so this mistake isn't
  reintroduced later in the name of the same optimization.
- **Transcript IDs: `github.com/oklog/ulid/v2`, not `google/uuid`.**
  Time-sortable, matching the DDL's `-- ULID, "tr_" prefix` comment.
  `google/uuid` was already available transitively (via minio-go) at zero
  marginal dependency cost, but ULIDs' sort-by-creation-order property was
  judged worth one new direct dependency.
- **Package split: `internal/transcripts` (domain) vs. `internal/httpapi`
  (transport).** Domain logic (validation, hashing, the Postgres `Store`)
  has zero `net/http` dependency, so it's independently unit-testable and
  reusable by the future M5 worker. HTTP handlers stay a thin adapter
  layer: decode → call `Store` → map errors to status codes.
- **Front-matter and provenance markers are entirely code-owned, never
  LLM-authored** (carried forward from the PRD, reaffirmed as a load-
  bearing constraint for later milestones) — not an M1 code change, but
  recorded here since it shapes the `internal/transcripts` /
  `internal/memtree` (M2) boundary.

---

## Cross-cutting

- **Race-recovery code that matches a Postgres error should match a named
  constraint, not an auto-generated one.** `idempotency_key`'s UNIQUE
  constraint was initially left unnamed (Postgres auto-generates
  `<table>_<column>_key`), and `Store.Create`'s race-recovery path matched
  that implicit name as a string. Found during code review: a future
  schema refactor (rename the column, convert to a table-level
  constraint) would silently break the match with no compile error,
  degrading a benign concurrent-retry race into a 500. Fixed by naming the
  constraint explicitly in the migration
  (`transcripts_idempotency_key_uniq`) and matching that name. General
  rule going forward: any code that matches a DB error by
  constraint/index name must reference an explicitly-named constraint.
- **A `/code-review` pass is worth running after a milestone, not just
  before merge.** Run once after M1 shipped and had already been manually
  curl-verified; still surfaced 5 confirmed correctness bugs (a
  graceful-shutdown race, two validation bypasses, an idempotency hash
  collision, a resource leak) that manual testing hadn't hit because they
  require specific inputs (large integers past 2^53, a slow in-flight
  request during shutdown, a literal `metadata: null`) that a
  straight-line verification pass doesn't naturally produce.
