# Engram — Build Tasks

Tracking file for implementing `docs/memory-wiki-prd.md` ("engram"). Work through
milestones roughly in order (M0 → M8); within a milestone, tasks without a listed
dependency on each other can be parallelized (e.g. handed to separate sub-agents).

Each task names the PRD section(s) it implements — **read that section before
starting the task**, it has the authoritative detail (schemas, exact prompts,
endpoint shapes) that this file intentionally doesn't repeat.

Legend: `[ ]` not started · `[~]` in progress · `[x]` done

---

## M0 — Scaffolding & Local Infra
**Goal:** `docker compose up` boots a healthy, empty system (no features yet).
**Depends on:** nothing — do this first.

- [x] Go module + directory layout (`cmd/app`, `internal/...` packages per §2/§3) — PRD §2, §3
- [x] `app api` / `app worker` / `app all` subcommands — PRD §2
- [x] docker-compose.yml: `api`, `worker`, `postgres`, `minio` services — PRD §2, §11
- [x] Config via env vars — implemented: `HTTP_ADDR`, `LOG_LEVEL`, `DATABASE_URL`, `S3_*`. Deferred: `LLM_PROVIDER`, `LLM_API_KEY`, `WORKER_CONCURRENCY`, retry/backoff — nothing consumes them yet (M3/M5) — PRD §11
- [x] Migrations: hand-rolled runner (`internal/db/migrate.go`), not golang-migrate — see decision below — PRD §3, §6
- [x] DB schema migration: `transcripts`, `messages`, `jobs` tables + `idx_jobs_pending` — PRD §6 (full DDL, verbatim)
- [x] MinIO bucket auto-create at startup — PRD §11
- [x] Write static `_schema.md` into bucket at startup, unconditional overwrite each boot — PRD §7
- [x] `GET /healthz` (DB + object store reachability) — PRD §11
- [x] Structured logging via stdlib `log/slog`, JSON handler — PRD §11

> Design notes (resolved in brainstorm):
> - `_schema.md` stays fully static/code-owned — no live index, no LLM-driven evolution. `go:embed`d in `internal/objectstore/schema.md`.
> - Migrations: hand-rolled runner instead of golang-migrate (single dev, single Postgres target, no rollback need). Wrapped in a Postgres advisory lock (`internal/db/migrate.go`) since `api` and `worker` boot concurrently in compose and would otherwise race on `CREATE TABLE IF NOT EXISTS` in Postgres's own catalog — hit and fixed this during M0.
> - Router: stdlib `net/http.ServeMux` (Go 1.22+ method+wildcard routing), no chi — covers the `/memories/{path...}` need called out in the PRD's stack table.
> - Logging: stdlib `log/slog`, no zerolog/zap.

Verified end-to-end: `docker compose up --build` from a clean volume state brings up all four services with no manual steps; `GET /healthz` returns `200 {"status":"ok",...}`; `_schema.md` confirmed present in the bucket via `mc cat`; a restart re-runs migrations idempotently (no duplicate-apply, no advisory-lock deadlock); `go run ./cmd/app all` works standalone against compose-exposed ports.

> Follow-up fix (found during M1 verification): `EnsureBucket` had the same class of concurrent-boot race as the migration runner — `api`/`worker` both call `BucketExists`→`MakeBucket` and can both see "doesn't exist," so the loser got `BucketAlreadyOwnedByYou`. Fixed in `internal/objectstore/objectstore.go` by tolerating that error code as success rather than trying to prevent the race.

---

## M1 — Transcript API
**Goal:** clients can POST/GET transcripts against Postgres; jobs enqueue transactionally.
**Depends on:** M0.

- [x] Structured error envelope + validation helpers — PRD §4 (Error envelope)
- [x] `POST /transcripts` — structured body + `{"text": "..."}` shorthand, single-txn insert (transcript + messages + job row) — PRD §4
- [x] `Idempotency-Key` handling (same key+hash → 200 existing; same key+different hash → 409) — PRD §4
- [x] Bitemporal fields: `occurred_at` (client) vs `ingested_at` (server) — PRD §4
- [x] Validation: non-empty messages, unique `seq`, body ≤256KB, message ≤100KB → `422` — PRD §4
- [x] `GET /transcripts/:id` (envelope incl. job-derived `status`, `memory_files_written`) — PRD §4
- [x] `GET /transcripts/:id/messages` — **cursor pagination (`after`/`limit`), not `offset`/`limit`** — see notes below — PRD §4
- [x] `POST /transcripts/:id/retry` (failed → pending, attempts cleared, `next_run_at=now()`) — PRD §4

> Design notes (resolved with the user during M1 planning — all deliberate departures from the PRD's literal text):
> - **Job status vocabulary.** PRD §4 prose uses `completed`; the §6 DDL (as originally applied) used `'done'`. Fixed at the source instead of translating in code: edited `0001_init.sql`'s CHECK constraint to `'completed'` (required a local `docker compose down -v` to reapply — no other environment depended on the old value). DB and API status strings are now identical everywhere, so no mapping function exists.
> - **Pagination.** `GET /transcripts/:id/messages` uses keyset/cursor pagination (`after`=last seq seen, `limit`) instead of the PRD's literal `offset`/`limit` — `OFFSET` forces Postgres to scan-and-discard every skipped row even with an index; `messages`' PK `(transcript_id, seq)` lets `WHERE seq > :cursor ORDER BY seq LIMIT :n` ride that index directly. Response includes `next_cursor`/`has_more`/`total`.
> - **Idempotency hashing.** `payload_hash` hashes a canonicalized re-serialization of the request body (`internal/transcripts/idempotency.go`), not the raw bytes — otherwise semantically-identical retries with reordered JSON keys would hash differently and spuriously `409` instead of replaying. Go's `encoding/json` sorts map keys alphabetically on marshal, so this is free (no new dependency); verified live that reordered-but-identical bodies replay as `200` while genuinely different bodies still `409`.
> - **Transcript IDs.** `github.com/oklog/ulid/v2` for time-sortable `tr_<ULID>` IDs, matching the DDL's `-- ULID, "tr_" prefix` comment (new direct dependency).
> - Package split: `internal/transcripts` (pure validation/hashing + Postgres `Store`, no `net/http`) vs `internal/httpapi` (thin handlers). `internal/httpapi/response.go` introduces the repo's first shared JSON/error-envelope helpers.
> - Found and fixed a second concurrent-boot race during verification: `EnsureBucket` (M0 code) — see M0 notes above.

Verified end-to-end against a fresh `docker compose up --build` (post volume-wipe): create (structured + `text` shorthand), get (with/without `include_messages`), cursor pagination (mid-list and end-of-list), idempotency replay/conflict (including the reordered-JSON-keys case), all `422` validation paths, `404`, and the full retry lifecycle (`failed`→`pending`→`409` on a second retry, `404` on a nonexistent transcript). Unit tests: `internal/transcripts/{idempotency,request}_test.go`, `internal/httpapi/pagination_test.go` — all passing (`go test ./...`).

### Post-M1 code review fixes

An 8-angle `/code-review` pass (correctness + reuse/simplification/efficiency/altitude/conventions, each independently verified) found 10 issues, all addressed:

- **Correctness (5, all confirmed live with curl before/after)**:
  - Graceful shutdown could close the Postgres pool before `http.Server.Shutdown` actually finished draining in-flight requests (`ListenAndServe` returns `ErrServerClosed` as soon as `Shutdown` closes the listeners, not when the drain completes — `cmd/app/main.go` now blocks on a `shutdownDone` channel and logs `Shutdown`'s error).
  - `{"text": "..."}` shorthand had no `MaxMessageContentBytes` check, unlike the structured `messages` path — could accept up to ~256KB in one message vs. the documented 100KB cap.
  - `metadata: null` bypassed the "must be a JSON object" rule (`json.Unmarshal` of `null` into a map is a documented no-op) — now explicitly rejected.
  - `HashPayload`'s canonicalization decoded numbers as `float64`, so two distinct integers above 2^53 in `metadata` could collide to the same hash and cause a false idempotent-replay instead of `409` — switched to `json.Decoder.UseNumber()`.
  - `bootstrap()` leaked the Postgres pool on every error path after `db.Connect` succeeded (masked today by `main()`'s immediate `os.Exit(1)`, but a leaky contract) — now closes it on every failure branch.
  - **One self-caught regression**: first attempt at the `HashPayload` fix also made it take the parsed `CreateInput` instead of raw bytes (to avoid a second full-body JSON decode). Live idempotency testing caught that this bakes the server-defaulted `occurred_at` (set to `time.Now()` when the client omits it) into the hash, breaking replay for any request without an explicit `occurred_at` — reverted to hashing raw bytes (keeping the `UseNumber` fix), documented why in the code.
- **Cleanup (3)**: extracted `resolveReplay` (was duplicated between `Create`'s pre-check and its unique-violation race-recovery branch); extracted `transcriptColumns`/`scanTranscript` (the 7-column transcript SELECT/RETURNING list and scan order was independently copy-pasted 3×); gave `idempotency_key`'s UNIQUE constraint an explicit name (`transcripts_idempotency_key_uniq`) instead of relying on Postgres's auto-generated one, which the race-recovery code matches by string.
- **Efficiency (1)**: `ListMessages` combined its 3 sequential round-trips (exists check, count, page) into 1 in the common case (page has ≥1 row, via a scalar-subquery total riding along with the page), falling back to the exists+count queries only for the empty-page edge case — verified `total`/`has_more`/`next_cursor` stay correct at every pagination boundary.

Migration edited again for the explicit constraint name (another `docker compose down -v` to reapply). Full curl regression re-run after every fix; all still green.

---

## M2 — Memory File Format & Tree Primitives
**Goal:** pure, unit-testable building blocks that both the worker and read API depend on. No DB/object-store wiring required — good candidate to hand to a sub-agent in isolation.
**Depends on:** M0 (module layout only).

- [ ] Path/slug validator — categories enum, `^[a-z0-9-]{1,60}$` slugs, depth cap 3, reserved names (`grep`, `_schema.md`) rejected as LLM targets — PRD §7
- [ ] Front-matter parser + reserializer (`path`, `updated_at`, `source_transcripts`) — code-owned, never touched by the merge LLM — PRD §7, §8 (step 5)
- [ ] Provenance marker format: parse `^tr_id @date`, strip for default cat/grep view — PRD §7, §5
- [ ] Fresh-file renderer (code, no LLM, used when target file doesn't exist yet) — PRD §7, §8 (step 5)

---

## M3 — LLM Interface & Stub Provider
**Goal:** `Extractor`/`Merger` interfaces exist; stub makes the rest of the system testable without an API key.
**Depends on:** nothing functionally; can start immediately and run parallel to M1/M2.

- [ ] `Extractor` / `Merger` interfaces — PRD §3
- [ ] `stub` provider — deterministic canned outputs keyed by fixture — PRD §3
- [ ] `anthropic` provider — real calls, JSON mode, temperature 0 — PRD §3
- [ ] `openai` provider — same contract — PRD §3

---

## M4 — Extraction & Merge Prompts
**Goal:** the two LLM call sites implement the exact prompts/policy from the PRD.
**Depends on:** M3 (interfaces), M2 (front-matter ownership boundary — model sees body only).

- [ ] Extraction prompt (verbatim from §9) + code-side validation (category enum, slug regex, ≤200 char soft / 300 hard cap, ≤50 facts/list) — PRD §9
- [ ] Merge prompt (verbatim from §9) + policy table semantics (APPEND / MERGE / UPDATE / SKIP, cross-linking, supersede-never-delete) — PRD §9

---

## M5 — Worker Pipeline
**Goal:** end-to-end background processing — claim → extract → route → apply → complete — with full reliability semantics.
**Depends on:** M1 (jobs table populated), M2, M3, M4.

- [ ] Job claiming query (`SKIP LOCKED`, stale-lock reap at 10min, `next_run_at` backoff gating) — PRD §8 (step 1)
- [ ] Extract stage + checkpoint to `jobs.extraction_result` (skip if already set) — PRD §8 (step 2-3)
- [ ] Route stage (code, no LLM): validate + group facts by target file against current tree listing — PRD §8 (step 4)
- [ ] Apply stage per file: ledger check (skip if `source_transcripts` already lists this transcript) → fresh-file render / `events/` code-append / merge (LLM #2) → validate → PUT — PRD §8 (step 5)
- [ ] No-loss invariant validator (every old provenance marker present in new body) — PRD §8, §9
- [ ] Failure policy: transient → backoff + retry (max 3 attempts) → `failed`; merge-validation-fails-twice → `## Unmerged` + `completed_with_warnings`; empty transcript → cheap completion — PRD §8 (Failure policy)

---

## M6 — Memory Read API
**Goal:** ls/cat/grep over the tree MinIO holds.
**Depends on:** M0 (bucket), M2 (stripping/parsing). Can be built/tested against hand-seeded objects without waiting on M5.

- [ ] `GET /memories/{path...}` — directory → ls (non-recursive default, `?recursive=true` if time permits) — PRD §5
- [ ] `GET /memories/{path...}` — file → cat (provenance/front-matter stripped by default = canonical line-number space; `?provenance=true`, `Accept: application/json`) — PRD §5
- [ ] `GET /memories/grep?q=&path=&ignore_case=&regex=` — substring default, RE2 regex opt-in, path scoping, 100-match cap + `truncated`, list+download+scan impl — PRD §5

---

## M7 — Testing Pyramid
**Goal:** the reliability and quality claims in the PRD are actually verified. In practice, write unit tests alongside M2-M5 as you go rather than strictly last — this milestone exists so integration/E2E/evals don't get skipped under time pressure.
**Depends on:** threaded through M1-M6.

- [ ] Unit: path/slug validators, provenance parse+strip, front-matter reserialize, routing, idempotency-ledger check, merge-output validation, error envelope, relative-date fixtures — PRD §10 (Unit row)
- [ ] Integration (testcontainers pg+minio): ingest transaction atomicity, idempotency 200/409, `SKIP LOCKED` under concurrent workers, stale-lock reap, backoff scheduling, crash-replay fault injection (object store errors after first file write → retry writes exactly the missing file) — PRD §10 (Integration row)
- [ ] E2E (docker-compose, stub LLM): ingest 2-3 fixtures → poll status → assert tree via ls/cat/grep, raw-text transcript path, failed-job → retry → success — PRD §10 (E2E row)
- [ ] Prompt evals (real LLM, `-slow` build tag): 3 extraction fixtures (rich conversation, all-chitchat, adversarial relative-dates) + 3 merge fixtures (APPEND, UPDATE-contradiction, SKIP-duplicate) — PRD §10 (Prompt evals row)

---

## M8 — Docs & Polish
**Depends on:** everything above.

- [x] README with one-command run instructions — PRD §11
- [ ] Verify `docker compose up` is the actual single command end-to-end (fresh checkout, no cached images/volumes)
