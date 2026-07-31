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

> Key decisions from this milestone (static `_schema.md`, hand-rolled migrations, stdlib router/logging, the two concurrent-boot races found and fixed) are in `DECISIONS.md`.

Verified end-to-end: `docker compose up --build` from a clean volume state brings up all four services with no manual steps; `GET /healthz` returns `200 {"status":"ok",...}`; `_schema.md` confirmed present in the bucket via `mc cat`; a restart re-runs migrations idempotently (no duplicate-apply, no advisory-lock deadlock); `go run ./cmd/app all` works standalone against compose-exposed ports.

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

> Key decisions from this milestone (status-vocabulary fix, cursor pagination, idempotency hashing incl. a self-caught regression, ULID IDs, package split, named-constraint race recovery) are in `DECISIONS.md`.

Verified end-to-end against a fresh `docker compose up --build` (post volume-wipe): create (structured + `text` shorthand), get (with/without `include_messages`), cursor pagination (mid-list and end-of-list), idempotency replay/conflict (including the reordered-JSON-keys case), all `422` validation paths, `404`, and the full retry lifecycle (`failed`→`pending`→`409` on a second retry, `404` on a nonexistent transcript). Unit tests: `internal/transcripts/{idempotency,request}_test.go`, `internal/httpapi/pagination_test.go` — all passing (`go test ./...`).

### Post-M1 code review fixes

An 8-angle `/code-review` pass (correctness + reuse/simplification/efficiency/altitude/conventions, each independently verified) found 10 issues — 5 correctness, 3 cleanup, 1 efficiency, plus a regression self-caught and reverted while fixing one of them — all addressed. Details in `DECISIONS.md`. Full curl regression re-run after every fix; all still green.

---

## M2 — Memory File Format & Tree Primitives
**Goal:** pure, unit-testable building blocks that both the worker and read API depend on. No DB/object-store wiring required — good candidate to hand to a sub-agent in isolation.
**Depends on:** M0 (module layout only).

- [x] Path/slug validator — categories enum, `^[a-z0-9-]{1,60}$` slugs, depth cap 3, reserved names (`grep`, `_schema.md`) rejected as LLM targets — PRD §7
- [x] Front-matter parser + reserializer (`path`, `updated_at`, `source_transcripts`) — code-owned, never touched by the merge LLM — PRD §7, §8 (step 5)
- [x] Provenance marker format: parse `^tr_id @date`, strip for default cat/grep view — PRD §7, §5
- [x] Fresh-file renderer (code, no LLM, used when target file doesn't exist yet) — PRD §7, §8 (step 5)

> Key decisions from this milestone (hand-rolled front-matter parsing, multi-marker provenance) are in `DECISIONS.md`.

Verified via `go test ./internal/memtree/...` (no docker compose needed — pure, offline-testable package). Per the take-home-scope convention now in `CLAUDE.md`, each file has one solid happy-path test plus the edge cases that define the actual correctness contract (path rejections, multi-marker provenance), and a `t.Skip("TODO: ...")` stub naming further edge cases deferred for time.

---

## M3 — LLM Interface & Stub Provider
**Goal:** `Extractor`/`Merger` interfaces exist; stub makes the rest of the system testable without an API key.
**Depends on:** nothing functionally; can start immediately and run parallel to M1/M2.

- [x] `Extractor` / `Merger` interfaces — PRD §3
- [x] `stub` provider — deterministic, fixture-keyed with a deterministic default — PRD §3
- [x] `anthropic` provider — real calls, structured output (**not** temperature 0 — see `DECISIONS.md`) — PRD §3
- [~] `openai` provider — deferred with a TODO in `provider.go` (same contract, mechanical to add) — PRD §3

> Key decisions from this milestone (temperature removed from current Claude models, structured outputs instead, stub design, deferred OpenAI provider) are in `DECISIONS.md`.

Verified: `go test ./internal/llm/...` green; live boot confirms `llm provider ready provider=stub model=claude-opus-4-8`, and both misconfigurations (`anthropic` without a key, unknown provider) abort startup with a clear error rather than failing later mid-job. Prompts are placeholders pending M4; the compose host port is now `API_PORT`-overridable.

---

## M4 — Extraction & Merge Prompts
**Goal:** the two LLM call sites implement the exact prompts/policy from the PRD.
**Depends on:** M3 (interfaces), M2 (front-matter ownership boundary — model sees body only).

- [x] Extraction prompt (verbatim from §9) + code-side validation (category enum, slug regex, ≤200 char soft / 300 hard cap, ≤50 facts/list) — PRD §9
- [x] Merge prompt (verbatim from §9) + policy table semantics (APPEND / MERGE / UPDATE / SKIP, cross-linking, supersede-never-delete) — PRD §9

> Key decisions from this milestone (verbatim prompts as a testable artifact, code-owned provenance on `llm.Fact`, warnings-not-drops on validation failure, deferred prompt caching) are in `DECISIONS.md`.

Verified: `go test ./internal/llm/...` green — prompt-builder tests assert every `{placeholder}` is interpolated (a leftover token would ship the literal string to the model), and validation tests cover each rejection rule plus the profile-slug exemption and the 200–300 char tolerance band. Rendered prompts eyeballed against §9 side by side. `ValidateFacts` returns warnings rather than dropping silently; nothing calls it yet — M5's route stage is the consumer, and it writes them to `jobs.warnings`.

---

## M5 — Worker Pipeline
**Goal:** end-to-end background processing — claim → extract → route → apply → complete — with full reliability semantics.
**Depends on:** M1 (jobs table populated), M2, M3, M4.

- [x] Job claiming query (`SKIP LOCKED`, stale-lock reap at 10min, `next_run_at` backoff gating) — PRD §8 (step 1)
- [x] Extract stage + checkpoint to `jobs.extraction_result` (skip if already set) — PRD §8 (step 2-3)
- [x] Route stage (code, no LLM): validate + group facts by target file — PRD §8 (step 4)
- [x] Apply stage per file: ledger check → fresh-file render / `events/` code-append / merge (LLM #2) → validate → PUT — PRD §8 (step 5)
- [x] No-loss invariant validator — **occurrence-counting**, not set membership; see `DECISIONS.md` — PRD §8, §9
- [x] Failure policy: transient → backoff + retry (max 3 attempts) → `failed`; merge-validation-fails-twice → `## Unmerged` + `completed_with_warnings`; empty transcript → cheap completion — PRD §8 (Failure policy)

> Key decisions from this milestone (occurrence-counting no-loss invariant, claim-time attempt increment, events-slug repair, stub provenance fix) are in `DECISIONS.md`.

Verified live against a wiped stack, end to end:
- Ingest → `pending` → `completed` with `memory_files_written` populated; generated file has correct front-matter, ledger, derived title, and per-fact provenance markers, with the assistant turn correctly excluded.
- **Merge path**: a second transcript updated the same file — prior facts and their original provenance preserved, new fact appended with its own marker, `source_transcripts` now listing both.
- **Both idempotency layers**: a replayed job logged `replaying extraction checkpoint` (no re-extraction, zero tokens) and `memory file skipped; transcript already in ledger` (no duplicate facts).
- **Failure policy**: a bogus API key produced a real 401 → job back to `pending` with `attempts=1`, `next_run_at` in the future and `last_error` stored (no spin); exhausting `max_attempts` transitioned it to `failed`.

Unit tests cover routing (category→path mapping, grouping, events-slug repair, invalid-fact warnings) and the no-loss invariant. Queue claiming under concurrent workers and stale-lock reaping need real Postgres — deferred to M7's testcontainers suite.

---

## M6 — Memory Read API
**Goal:** ls/cat/grep over the tree MinIO holds.
**Depends on:** M0 (bucket), M2 (stripping/parsing). Can be built/tested against hand-seeded objects without waiting on M5.

- [x] `GET /memories/{path...}` — directory → ls, incl. `?recursive=true` — PRD §5
- [x] `GET /memories/{path...}` — file → cat (stripped by default = canonical line-number space; `?provenance=true`, `Accept: application/json` / `?format=json`) — PRD §5
- [x] `GET /memories/grep?q=&path=&ignore_case=&regex=` — substring default, RE2 regex opt-in, path scoping, 100-match cap + `truncated`, list+download+scan impl — PRD §5

> Key decisions from this milestone (`.md`-suffix path resolution, shared stripped view, schema-doc readability fix) are in `DECISIONS.md`.

Verified live against a pipeline-seeded tree:
- `ls` at root and on a subdirectory; `cat` in stripped, `?provenance=true`, and JSON forms (both `Accept:` and `?format=json`).
- **grep/cat line-number agreement**, the §5 guarantee: grep reported the Berlin fact at line 3 and the Willow fact at line 4, matching the default `cat` view exactly — both go through `memtree.StripBody`, so they cannot drift.
- grep substring / `ignore_case` / `regex` / `path=` scoping; empty result is `200` with `matches: []`, not `404`.
- Error paths: `404` for missing file and missing directory, `422 invalid_regex`, `422 missing_query`.
- `_schema.md` is listable, cat-able and greppable (§7) — see the bug note in `DECISIONS.md`.

The 100-match truncation cap and subtree scoping at scale need a seeded object store; deferred to M7's testcontainers suite.

---

## M7 — Testing Pyramid
**Goal:** the reliability and quality claims in the PRD are actually verified. In practice, write unit tests alongside M2-M5 as you go rather than strictly last — this milestone exists so integration/E2E/evals don't get skipped under time pressure.
**Depends on:** threaded through M1-M6.

- [x] Unit: path/slug validators, provenance parse+strip, front-matter reserialize, routing, merge-output validation, grep matchers, request validation, idempotency hashing — PRD §10 (Unit row)
- [x] Integration (testcontainers pg+minio): ingest transaction atomicity, idempotency 200/409 + an 8-way concurrent same-key race, `SKIP LOCKED` under 8 concurrent workers, stale-lock reap, backoff scheduling, checkpoint replay, **crash-replay fault injection** — PRD §10 (Integration row)
- [x] E2E (docker-compose, stub LLM): ingest → poll status → assert tree via ls/cat/grep, raw-text path, idempotency semantics, error envelopes — PRD §10 (E2E row)
- [x] Prompt evals (real LLM, `eval` build tag): 3 extraction fixtures (rich conversation, all-chitchat, adversarial suggestions/speculation) + 3 merge fixtures (APPEND, UPDATE-contradiction, SKIP-duplicate) — PRD §10 (Prompt evals row)

> Build tags used: `integration`, `e2e`, `eval` (the PRD's `-slow` sketch became three named tags — see `DECISIONS.md`). Run instructions and a layer-by-layer table are in the README.

Results: **unit 5 packages green with no Docker**; **integration 25 tests green** against real Postgres + MinIO (~4s), including the crash-replay test that faults the object store after the first file write and asserts the retry writes exactly the missing file with no duplicates; **E2E 9 tests green** against a live compose stack, driving only HTTP. Evals compile and skip cleanly without `LLM_API_KEY`.

Deferred TODO stubs from M2–M6 remain as-is: they name edge cases a production suite would cover, and the layers above now cover the behaviors that actually carry risk.

---

## M8 — Docs & Polish
**Depends on:** everything above.

- [x] README with one-command run instructions — PRD §11
- [x] Full-system review; findings triaged before any edits (see `DECISIONS.md` → M8)
- [x] Correctness: `stop_reason` handling (truncation + refusal), grep `truncated` boundary, `files_scanned` miscount
- [x] Structure: dropped `config`→`llm` import, shared `deps` (no duplicate store/tree construction), `Tree.Ping` (HTTP layer no longer holds a MinIO client), healthz through `writeJSON`
- [x] Ops: `.dockerignore`, non-root container, request-logging middleware
- [x] Docs: README gains an API reference, architecture sketch, package table, and a "deliberately not implemented" table; **all PRD deviations indexed in one table at the top of `DECISIONS.md`**
- [x] Verify `docker compose up` is the actual single command end-to-end (fresh checkout, no cached images/volumes)

Fresh-checkout verification: materialized a clean tree from `git ls-files` into a temp dir, removed the cached images, and ran one `docker compose up --build`. **Builds and boots in ~15s**, `/healthz` green, full loop (ingest → pipeline → grep) works, container confirmed running as uid 10001, request logging emitting one line per request with `/healthz` correctly suppressed at info level.

> The first fresh-checkout attempt **failed to build** — `middleware.go` and `.dockerignore` were still untracked, so they weren't in the simulated clone. Not an app bug, but exactly the class of "works on my machine" the check exists to catch: anything not committed does not exist for a reviewer.

Suites after polish: unit green · integration 25 green (5.1s) · E2E 9 green (9.6s, `-count=1`).

Scale characterized in the README (`## Scale`), with grep **measured** rather than estimated via `TestGrepScalingCurve`: ~0.32 ms/file, cleanly linear, comfortable to ~2,500 files. The measurement corrected my own estimate by ~5× and reordered the scaling risks — details in `DECISIONS.md`.

### Open items (deferred by agreement — to discuss)

All three resolved — see M13 below. `WORKER_CONCURRENCY` itself stays a deliberate non-goal as an env var; cross-*process* concurrency is implemented a different way (M9: `--scale worker=N`, safe via `user_id` partitioning + a per-user advisory lock).

---

## M9 — Multi-user partitioning for parallel worker extraction
**Goal:** implement the multi-tenancy extension point PRD §12 names (`users/{id}/` object-store prefix + user scoping in the schema) so worker processes can scale out safely — different users' jobs run concurrently, same-user jobs stay serialized, without needing conditional writes.
**Depends on:** M5 (worker pipeline), M6 (read API). Not part of the original PRD scope — see `DECISIONS.md` → M9 for the full reasoning and the PRD-deviation entries it adds.

- [x] `user_id` required on `POST /transcripts`; `self_role` optional, for per-speaker attribution in multi-party transcripts — new migration `0002_add_user_id.sql`
- [x] `objectstore.UserPath` translation boundary + `Tree.List(ctx, prefix)`; `memtree.ValidatePath` untouched
- [x] Per-user non-blocking Postgres advisory lock (`Queue.TryLockUser`) + no-backoff `Queue.Requeue` on lock contention; `Claim` threads `user_id` through a join with `transcripts`
- [x] Worker: `processNext` acquires the lock between claim and process; `treeListing`/`applyFile` scoped to the claimed job's user; `toLLMTranscript` relabels roles by `self_role` without touching the PRD-verbatim extraction prompt
- [x] Read API: `GET /memories/{user_id}/{path...}` and `/memories/{user_id}/grep`, with `_schema.md` merged back in at the root (it lives outside every user's prefix)
- [x] Tests: unit (`user_id`/`self_role` validation, `UserPath`, role relabeling), integration (`user_parallelism_test.go` — cross-user overlap, same-user non-overlap, requeue-without-burning-attempts, all live against real Postgres), e2e (tree isolation between users, self_role attribution, the `ServeMux` empty-segment redirect quirk)
- [x] Live demo: `scripts/demo-scale.sh` — `--scale worker=3`, concurrent multi-user ingestion, log-based proof of both properties, SQL check that every job reaches a terminal status

Verified live: full unit suite green; integration suite green (including the new parallelism suite) against real Postgres + MinIO; e2e suite green (12 tests) against a rebuilt `docker compose up -d --build` stack; `scripts/demo-scale.sh` run against `--scale worker=3` — 9/9 jobs completed, log analysis confirmed cross-user overlap occurred and same-user jobs never overlapped (paired by `job_id` so contention-and-requeue isn't miscounted as a violation).

Left open (see `DECISIONS.md` → M9): an `Idempotency-Key` reused across two different `user_id`s isn't addressed; `GET /transcripts/:id` stays unscoped (agreed scope was the memory-tree reads specifically).

---

## M10 — Third-party attribution in multi-party transcripts
**Goal:** stop losing a third party's own name when their statements are relabeled for extraction, so a durable fact about them (e.g. "Bob is moving to New York") gets attributed to them by name instead of being dropped or silently merged into the account owner's tree.
**Depends on:** M9 (`self_role`). Found by testing M9 against a real model rather than trusting the design — see `DECISIONS.md` → M10.

- [x] `toLLMTranscript` stops relabeling third parties to `"assistant"`; keeps their real name/role
- [x] `extractionPromptTemplate`'s `EXTRACT`/`DO NOT EXTRACT` bullets reworded (tracked PRD §9 deviation) to attribute a third party's own facts to them by name
- [x] `internal/llm/stub.go` updated to match (filters on `role != "user"` rather than `role == "assistant"`)

Verified: full eval suite re-run with no regressions on the pre-existing fixtures; `examples/alice-thirdparty-info.json` re-run live — Bob's move and birthday now land in `people/bob.md` / `events/...`, correctly attributed.

---

## M11 — Self identity, not the generic "user" label
**Goal:** the account owner's own facts should use their real name too (not just third parties, after M10) — self was still force-relabeled to the literal `"user"`, so every fact about them read as "User" instead of their name.
**Depends on:** M10. Same root cause, the other side of it — found immediately after M10 shipped, by reading real output.

- [x] `llm.Transcript` gains `SelfName`; `toLLMTranscript` stops relabeling self too (except the `{"text":...}` shorthand's synthetic `"text"` role, which still maps to `"user"`)
- [x] `formatTranscript` prepends a bracketed identity annotation to the `{transcript}` *data* slot when `SelfName` is set — no instructional-text change, so the default two-party/text-shorthand prompt stays byte-identical
- [x] `internal/llm/stub.go` reads `t.SelfName` (falling back to `"user"`) instead of assuming self is always literally `"user"`

Verified: eval suite +1 fixture, no regressions (the default-convention fixture still correctly says "the user's dog," confirming the annotation doesn't fire there); live re-test produces "Alice is meeting Bob for coffee..." instead of "User and Bob...".

---

## M12 — Rule collision, redundant facts, and events/projects categorization
**Goal:** three prompt-quality issues found by reading through everything ingested so far and asking "do the prompts need tweaking" rather than waiting for a bug report.
**Depends on:** M10/M11. See `DECISIONS.md` → M12 for full reasoning on each.

- [x] Narrowed the M10 EXTRACT bullet to exclude proposals/suggestions — a third party's *declined* proposal was being recorded as a fact about them, fragmenting one decision across two unlinked files
- [x] Gave the pre-existing "implied by a stronger fact" rule a worked example — redundant facts (e.g. "works at X" once a promotion "at X" was already captured) were landing in fresh profile files with no dedup pass to catch them
- [x] Narrowed the `events` category to mean a discrete, one-time occurrence — `events/` is hardcoded append-only with no merge/dedup, so an evolving commitment miscategorized there produced near-duplicate lines across separate ingestions

Verified: 3 new eval fixtures, full suite at 9/9 (one mid-session multi-test failure diagnosed as API rate-limiting from rapid back-to-back real calls, not a regression — see `DECISIONS.md`). All three live-verified against a fresh wipe+reseed of `examples/`.

---

## M13 — Closing the M8 open items: index, config knobs, CI
**Goal:** clear the three items deferred since M8 rather than let them sit indefinitely.
**Depends on:** nothing new — pure follow-through on existing infrastructure.

- [x] `idx_jobs_stale_processing` — partial index on `jobs(locked_at) WHERE status='processing'`, mirroring `idx_jobs_pending`'s shape, for the stale-lock reaper's claim branch that previously had no index at all — new migration `0003_add_stale_lock_index.sql`
- [x] `WORKER_MAX_ATTEMPTS` / `WORKER_BACKOFF_BASE` env vars (PRD §11's "retry/backoff settings"), threaded through `config.Config` → `transcripts.Store.MaxAttempts` (stamped on every job `Create` enqueues) and `worker.Queue.BackoffBase` (the unit `Reschedule`'s exponential backoff multiplies). Both are exported, mutable fields defaulting to today's hardcoded values (3, 1m) rather than constructor parameters, so every existing `NewStore(pool)`/`NewQueue(pool)` call site — five integration test files plus `main.go`'s own former shape — kept compiling unchanged
- [x] `.github/workflows/ci.yml` — unit (build/vet/gofmt/test, no dependencies) + integration (testcontainers) + e2e (real `docker compose up`, stub provider) on every push/PR. Eval suite deliberately excluded, matching the project's own already-documented stance (costs money, non-deterministic)

Verified live: fresh migration confirms `idx_jobs_stale_processing` exists; ingested a transcript with `WORKER_MAX_ATTEMPTS=1` and confirmed the job row's `max_attempts` column reads `1`, not the default `3`; all three CI jobs' exact steps run locally — unit green, integration green, e2e green (12/12) against a stub-provider stack matching what CI will actually run (no `.env` committed, so `LLM_PROVIDER` defaults to `stub`).

Left as explicitly deferred (not part of this pass): `Idempotency-Key` scoping per `user_id` (tracked in the README's "deliberately not implemented" table) and the date-resolution precision variance noted during earlier prompt review — both judged not worth the churn right now.
