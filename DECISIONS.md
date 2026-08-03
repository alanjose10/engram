# Decisions Log

Key technical decisions made while building engram, with the reasoning
behind them, for later reference. Organized by milestone; append new
entries under the current milestone's heading (add a new heading when a
milestone starts). This is a decisions log, not a status tracker — see
`TASKS.md` for what's done/pending.

**`docs/memory-wiki-prd.md` is deliberately left untouched.** It is the
record of what was *designed*, not what shipped. Rewriting it to match the
build would erase the delta — and the delta is the interesting part. Every
divergence is recorded here instead, and the table immediately below is the
complete index of them.

---

## PRD deviations — complete index

Every place the implementation departs from `docs/memory-wiki-prd.md`, with
a pointer to the full reasoning. Nothing here is accidental drift; each row
was a decision.

| PRD says | We shipped | Why (detail below) |
|---|---|---|
| §6 DDL: job status `'done'` | `'completed'` | §4 prose already said `completed`; matching them removes a translation layer entirely — M1 |
| §4: `?offset=&limit=` pagination | `?after=&limit=` cursor | `OFFSET` scans-and-discards; the `(transcript_id, seq)` PK makes keyset free — M1 |
| §4: `payload_hash` over the body | Hash over a **canonicalized** body | Reordered JSON keys otherwise 409 a legitimate retry — M1 |
| §3: "temperature 0" | No sampling params at all | `temperature`/`top_p`/`top_k` are **removed on current Claude models and return 400** — structured outputs give determinism instead — M3 |
| §3: `anthropic` **and** `openai` providers | Anthropic only | Same interface; mechanical rather than instructive. Explicit not-implemented error, not a silent fallback — M3 |
| §8: no-loss = "every marker **present**" | Marker **occurrence counts** must not decrease | Set membership is too weak: files hold several facts per transcript sharing one marker, so deleting one stays invisible — M5 |
| §8: `attempts + 1` on failure | Increment at **claim** time | Also bounds a crash loop, which the failure-path-only version cannot — M5 |
| §9: events slug `yyyy-mm-topic` | Missing date prefix is **repaired** from `occurred_at` | "Never drop a memorable fact" beats rejecting on a formatting technicality — M5 |
| §7: `_schema.md` reserved | Reserved for **writes**, fully readable | §7 also says it "is itself greppable" — the two clauses are about different verbs — M6 |
| §10: one `-slow` flag | Three tags: `integration`, `e2e`, `eval` | Different prerequisites (Docker / running stack / paid API key) — M7 |
| §11: `WORKER_CONCURRENCY`, retry/backoff env vars | Not configurable | Backoff/attempts are constants. Cross-*process* scaling is now safe via user_id partitioning + a per-user advisory lock (`--scale worker=N`) — see M9. There is still no intra-process `WORKER_CONCURRENCY` goroutine pool |
| §4: no `user_id`/`self_role` on a transcript | Both added; `user_id` required, `self_role` optional | Needed to scope and parallelize by tenant, and to attribute facts correctly in a multi-party transcript — M9 |
| §5: `GET /memories/{path...}` and `/grep` | `GET /memories/{user_id}/{path...}` and `/memories/{user_id}/grep` | Read-side isolation matching the write-side `user_id` scoping — an ingestion-only boundary would be a leak dressed up as isolation — M9 |
| §12.1: "single user, one tree" | Multi-user; one tree per user under `users/{id}/` | Implements the extension point §12 itself already named, not general multi-tenancy or auth (`user_id` stays trusted/client-supplied) — M9 |
| §9: extraction prompt reproduced verbatim | `EXTRACT`/`DO NOT EXTRACT` bullets reworded | The PRD's two-party framing (only "the assistant's" statements are excluded) breaks down once real third-party human speakers stop being flattened to a literal `"assistant"` role — their own facts either got dropped or merged into the account owner's tree with no attribution. Re-run through the eval suite with no regressions — M10 |
| (extends M10) self relabeled to `"user"` | Self keeps their own name too; a data-only identity annotation tells the model who "the user" is | Relabeling self had the same problem M10 fixed for third parties, the other side of it: every fact about the account owner came out as "User" instead of their real name. Fixed without touching instructional text — annotation lives in the `{transcript}` data slot, so the default two-party/text-shorthand prompt output stays byte-identical — M11 |
| (extends M10) "facts a speaker shares about themselves" EXTRACT bullet; terse "implied by a stronger fact" bullet | EXTRACT bullet narrowed to exclude proposals/suggestions; DO NOT EXTRACT's proposal bullet states it applies "no matter who is proposing"; "implied by a stronger fact" gained a worked example | Found by reading real output, not by inspection: a third party's declined proposal was getting recorded as a fact about *them*, fragmenting one decision across two unlinked files; unrelated redundant facts (e.g. "works at X" once a promotion "at X" was already captured) were landing in fresh profile files with no dedup pass to catch them. Re-run through the eval suite (2 new fixtures) with no regressions — M12 |
| §9: `events: a dated occurrence` | `events` narrowed to a discrete, one-time occurrence; evolving plans/commitments explicitly redirected to `projects` even with a target date | `events/` is hardcoded append-only with no merge/dedup pass — a category mistake there compounds silently, producing duplicate lines across separate ingestions instead of one updated line (observed for real with a marathon-training fact). Re-run through the eval suite (1 new fixture) with no regressions — M12 |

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

### Post-M1 code review fixes

An 8-angle `/code-review` pass (correctness + reuse/simplification/
efficiency/altitude/conventions, each finding independently re-verified
before being reported) found 10 issues, all addressed:

- **Correctness (5, each confirmed live with curl before/after the fix)**:
  - Graceful shutdown could close the Postgres pool before
    `http.Server.Shutdown` actually finished draining in-flight requests —
    `ListenAndServe` returns `ErrServerClosed` as soon as `Shutdown` closes
    the listeners, not when the drain completes. `cmd/app/main.go` now
    blocks on a `shutdownDone` channel and logs `Shutdown`'s error instead
    of discarding it.
  - `{"text": "..."}` shorthand had no `MaxMessageContentBytes` check,
    unlike the structured `messages` path — could accept up to ~256KB in
    one message vs. the documented 100KB cap.
  - `metadata: null` bypassed the "must be a JSON object" rule
    (`json.Unmarshal` of `null` into a Go map is a documented no-op that
    returns no error) — now explicitly rejected.
  - `HashPayload`'s canonicalization decoded numbers as `float64`, so two
    distinct integers above 2^53 in client-controlled `metadata` could
    collide to the same hash and cause a false idempotent-replay instead
    of `409` — switched to `json.Decoder.UseNumber()`.
  - `bootstrap()` leaked the Postgres pool on every error path after
    `db.Connect` succeeded (masked today by `main()`'s immediate
    `os.Exit(1)`, but a leaky contract) — now closes it on every failure
    branch.
- **Cleanup (3)**: extracted `resolveReplay` (idempotent-replay resolution
  was duplicated between `Create`'s pre-check and its unique-violation
  race-recovery branch); extracted `transcriptColumns`/`scanTranscript`
  (the 7-column transcript SELECT/RETURNING list and scan order was
  independently copy-pasted across 3 query sites); named the
  `idempotency_key` UNIQUE constraint explicitly (see the cross-cutting
  entry below).
- **Efficiency (1)**: `ListMessages` combined its 3 sequential Postgres
  round-trips (exists check, count, page fetch) into 1 in the common case
  — a scalar-subquery total rides along with the page query — falling
  back to the exists+count queries only for the empty-page edge case.
  Verified `total`/`has_more`/`next_cursor` stay correct at every
  pagination boundary (mid-list, last page, past-the-end).

See the idempotency-hashing entry above for the regression caught and
reverted while implementing the `HashPayload` fix.

---

## M2 — Memory File Format & Tree Primitives

- **Hand-rolled front-matter parsing, no YAML library.** The front-matter
  schema is fixed to exactly three code-owned keys (`path`, `updated_at`,
  `source_transcripts`) and never contains arbitrary content — the PRD is
  explicit that this is entirely code-owned, never LLM-authored. A full
  YAML parser buys generality (multiline scalars, anchors, nested
  structures) this format will never use, in exchange for a new
  dependency. Continues the M0/M1 pattern (hand-rolled migrations, stdlib
  router/logging) of preferring ~30 lines of obvious code over a
  dependency when the actual format need is narrow and fixed.
- **Provenance parsing supports multiple markers per line, not just one.**
  The PRD's file-anatomy example (§7) only ever shows a single
  `^tr_id @date` marker, but the merge policy table (§9) requires a line
  to accumulate more than one over time — a MERGE keeps both the old and
  new fact's markers, and a SKIP (exact duplicate) appends the new
  transcript's id to the existing line's provenance. Read the PRD as a
  whole rather than the example literally: `ParseLine` parses zero-or-more
  trailing markers per line. This is also the primitive the M5 worker's
  "no-loss invariant" check (§8: every old provenance marker must survive
  a merge) will reuse directly.
- **Path depth cap interpreted as ≤3 total path segments.** The PRD says
  "depth cap 3" without defining the unit precisely. Interpreted as
  `category/[subdir/]file.md` — at most 3 segments total, not 3
  subdirectory levels below the category. Documented as an explicit
  judgment call in `internal/memtree/path.go` since the PRD text alone
  doesn't fully disambiguate it.

---

## M3 — LLM Interface & Stub Provider

- **The PRD's "temperature 0" is no longer implementable — structured
  outputs replace it.** PRD §3 specifies "JSON mode / structured output;
  temperature 0". On current Claude models (Opus 4.8, Sonnet 5, Fable 5),
  `temperature`, `top_p`, and `top_k` have been **removed from the API and
  return a 400** — so the requested setting would break every call rather
  than making it deterministic. The provider therefore sets no sampling
  parameters at all, and gets output stability from (a) a constrained JSON
  schema on extraction via `output_config.format`, which guarantees a
  parseable, enum-validated shape, and (b) explicit prompt constraints.
  This is the current recommended approach and is arguably a stronger
  guarantee than temperature 0 ever gave, but it is a real deviation from
  the PRD text and is called out in `internal/llm/anthropic.go`.
- **Model default is `claude-opus-4-8`, overridable via `LLM_MODEL`.** The
  PRD names providers but not a model.
- **Stub design: fixture-keyed with a deterministic fallback.** An exact
  fixture registered for a transcript ID wins; otherwise the stub emits one
  `knowledge` fact per user turn (skipping assistant turns, per the §9 rule
  that the assistant's own suggestions aren't extractable). The fallback
  exists so a reviewer with no API key gets a real populated memory tree
  from an unseeded end-to-end run rather than an empty one. `Merge`
  deliberately implements **only** the APPEND row of the §9 policy table —
  faking MERGE/UPDATE/SKIP would make merge-behavior tests meaningless,
  since they'd be asserting against the fake rather than the policy.
- **`llm.Fact` and `memtree.Fact` are separate types on purpose.** The
  former carries the LLM's *proposed* routing (category + slug, unvalidated);
  the latter carries a resolved destination and provenance. The M5 router is
  the boundary that validates one into the other — collapsing them would
  erase the distinction between "the model suggested this" and "this passed
  validation".
- **Provider constructed during bootstrap, not lazily at first use.** A bad
  `LLM_PROVIDER` or a missing key now aborts startup with a clear error
  instead of surfacing as a failed job much later. Verified live for both
  misconfigurations.
- **OpenAI provider deferred** (take-home scope, per `CLAUDE.md`): it
  satisfies the same two-method interface, so building it is mechanical
  rather than instructive. `provider.go` returns an explicit
  not-implemented error with a TODO rather than silently falling back, so
  the deferral is visible at runtime instead of surprising.

---

## M4 — Extraction & Merge Prompts

- **Prompts are reproduced verbatim from PRD §9 and treated as a
  versioned artifact, not as code to be improved.** §10's evals score
  extraction recall/precision and merge edit quality *against these exact
  instructions*, so silently rewording them invalidates the fixtures rather
  than beating them. The prompt-builder tests assert that every
  `{placeholder}` is interpolated — a surviving `{tree_listing}` token
  would otherwise ship the literal string to the model and degrade quality
  invisibly, which is exactly the class of bug that's hard to notice in
  output review.
- **Prompt caching deliberately deferred, with the reason recorded.** The
  obvious optimization is a cached static instruction prefix plus a
  volatile data suffix. It doesn't work as-is: the extraction prompt
  interpolates `{occurred_at}` *inside* the WRITING RULES block, mid-prefix,
  which defeats a prefix cache. Restructuring to move that interpolation
  after the instructions would enable caching but changes the prompt — so
  it needs an eval run to confirm quality doesn't move first. Noted as a
  TODO in `prompts.go` rather than done blind.
- **`llm.Fact` carries code-owned `TranscriptID` + `OccurredAt`, stamped
  after extraction.** The §9 response schema deliberately doesn't include
  provenance, and the model has no reliable knowledge of either value — but
  both are load-bearing (the merge policy's UPDATE row compares
  `occurred_at`, and the per-file ledger keys on transcript ID). Stamping
  them from the transcript in the provider keeps the model out of a
  correctness-critical field. This also let the merge prompt's `{id}` /
  `{date}` come from the fact batch, preserving the PRD's `Merge(ctx,
  FileBody, []Fact, TreeListing)` signature instead of widening it.
  Precondition, documented at the call site: all facts in one merge call
  come from a single transcript (true by construction — one job per
  transcript, grouped by target file).
- **Validation warns, never silently drops.** `ValidateFacts` returns
  `(kept, warnings)`; every rejected fact produces a `Warning` carrying the
  fact text and a specific reason, destined for `jobs.warnings` (§8). A
  silent filter here would make bad prompt output look like a quiet model,
  which is the hardest failure mode to debug.
- **The 200/300-char gap is tolerance, not a second limit.** Facts between
  the prompt's stated 200-char target and the 300-char hard rejection are
  kept *without* a warning — warning on them would train the reader to
  ignore warnings for a case the PRD explicitly calls acceptable.
- **Category/slug validation duplicates memtree's rules on purpose.** This
  layer validates what the *model proposed*, before any path exists;
  `memtree.ValidatePath` validates the resulting path on the write path.
  Same regex, different question — collapsing them would mean either
  validating a path that hasn't been constructed yet, or letting an invalid
  category reach path construction. `events`-specific slug shape
  (`yyyy-mm-topic`) is checked only at path construction, where it belongs.

---

## M5 — Worker Pipeline

- **The no-loss invariant counts marker occurrences; PRD §8's literal
  wording is too weak.** §8 says "every provenance marker present in the
  old body appears in the new body" — set membership. Implemented that way
  first, and a unit test immediately exposed the hole: a file normally
  holds several facts from the *same* transcript, which share an identical
  marker, so deleting one of them leaves the marker still "present" via its
  siblings and the check passes. Switched to requiring each marker's
  occurrence count to be non-decreasing. This stays correct against the §9
  policy table because every rule there maps one new fact onto one existing
  line — no rule consolidates two existing lines — so a legitimate merge
  never reduces a count. Worth noting the invariant is the whole reason a
  bad merge degrades into `## Unmerged` instead of silently losing history,
  so a weak version of it would have been quietly load-bearing.
- **`attempts` increments at claim time, not on failure.** §8 describes
  `attempts + 1` on the transient-failure path. Same end state there, but
  incrementing at claim also bounds a crash loop: a worker that dies
  mid-job is reclaimed by the stale-lock reaper, and if the counter only
  advanced on a *graceful* failure that cycle would repeat forever.
- **Events slugs are repaired, not rejected.** The prompt asks for
  `yyyy-mm-topic`; a model returning a bare topic would otherwise have a
  perfectly good fact rejected on a formatting technicality. The router
  prefixes it from the fact's own `occurred_at` — a deterministic repair
  using data the pipeline already holds, not invented content. Aligns with
  the PRD's "never drop a memorable fact" principle.
- **The stub had to emit provenance markers.** Caught during the first
  live end-to-end run, not by unit tests: every stub merge was failing the
  worker's validator and dumping facts under `## Unmerged`
  (`completed_with_warnings` on every job). The stub was appending bare
  `- fact` lines while the merge prompt explicitly requires "Every line
  keeps its provenance markers". A stub that violates a constraint the real
  model is held to means the keyless E2E path exercises only the failure
  branch — precisely the opposite of what the stub exists for. Fixed, and
  the stub test now asserts the marker. General lesson: a fake that doesn't
  satisfy the system's own invariants tests the wrong path.
- **Job-queue SQL lives in `internal/worker`, not a separate `jobs`
  package.** `transcripts.Store` already touches the jobs table, so there
  are now two writers — but they're different query sets serving different
  concerns: the API-facing lifecycle (create, retry, read status) versus
  the worker-facing claim/checkpoint/complete. The worker is the only
  consumer of the latter, so co-locating keeps it cohesive rather than
  adding a package boundary that nothing else crosses.
- **`all` now waits for the worker to drain on shutdown.** Same
  shutdown-ordering trap the API server had: `main`'s deferred
  `pool.Close()` would otherwise run while a job was still mid-flight.
  Added a `WaitGroup` around the worker goroutine.
- **Serial by design, concurrency deferred.** One job at a time means
  concurrent read-modify-write on a memory file cannot happen, which is why
  no CAS is needed on the object store (§2). `WORKER_CONCURRENCY > 1` needs
  conditional PUTs first; noted as a TODO at the loop rather than
  half-implemented.

---

## M6 — Memory Read API

- **Two bugs around `_schema.md`, both found only by running it.** §7 says
  the schema doc is "a reserved name like `grep`; the router never targets
  it" *and* that it "is itself greppable". I collapsed those into one rule
  and excluded it from every listing — which silently broke the
  self-describing-tree property that is the entire reason for publishing it
  inside the tree. The two clauses are about different verbs: never a
  **write** target, always **readable**. The exclusion belongs in the
  worker's `treeListing` (what the LLM may write to), not in the object
  store's `List` (what readers see). Fixing that exposed a second bug
  immediately behind it: `_schema.md` has no front-matter, so `ParseFile`
  failed and `cat` returned a 500 while `grep` skipped it silently. The
  read API now degrades to "whole object is the body" when front-matter is
  absent — `cat` shouldn't require a file format.
- **`.md` suffix resolves file-vs-directory.** Every memory file ends in
  `.md` by schema, so the suffix is a reliable discriminator. The
  alternative — speculatively fetching the object and falling back to a
  listing on 404 — costs a wasted round trip on every directory request.
- **cat and grep share one stripped view.** Both call
  `memtree.StripBody`, so a grep hit's `line_number` addresses exactly the
  line the default `cat` renders. Verified live rather than assumed. Making
  this a shared function rather than two parallel implementations is what
  makes the §5 "grep → cat → jump-to-line lines up" guarantee structural
  instead of coincidental.
- **Regex is compiled once, up front.** An invalid pattern is a `422
  invalid_regex` before any file is fetched, rather than a per-file failure
  partway through a scan. Go's RE2 has no backtracking, so a user-supplied
  pattern can't cause catastrophic blowup — the ReDoS class simply doesn't
  exist here.
- **A single unreadable file doesn't fail the whole search.** grep logs and
  skips it, on the reasoning that a partial result is more useful than a
  500 — the opposite tradeoff from the write path, where partial success is
  what the whole checkpoint/ledger design exists to avoid.
- **Empty directories read as 404, except the root.** Object stores have no
  real directories, so "no entries under this prefix" and "does not exist"
  are genuinely the same condition. The root is the one case where an empty
  listing is legitimate — a tree with nothing ingested yet.

---

## M7 — Testing Pyramid

- **This is the one milestone where the take-home "lean tests" convention
  in `CLAUDE.md` deliberately does not apply.** Everywhere else the
  convention trims edge cases to a `t.Skip` stub; here the pyramid *is* the
  deliverable, so the integration and E2E layers are written out properly.
  The earlier stubs are left in place — they document the intended surface,
  and the new layers cover the behaviors that actually carry risk.
- **Three named build tags instead of the PRD's single `-slow` flag.**
  §10 sketches one flag, but the three slow layers have genuinely different
  prerequisites: `integration` needs Docker, `e2e` needs an already-running
  stack, `eval` needs an API key and real money. Collapsing them into one
  tag would mean you can't run the free-and-hermetic Docker tests without
  also firing paid model calls. `go test ./...` stays fast and dependency-free.
- **The worker's object store became a `TreeStore` interface, purely to
  make crash-replay testable.** The PRD asks for a fault-injection hook so
  the crash-replay test is deterministic rather than process-killing. A
  one-method-per-operation interface satisfied by `*objectstore.Tree` is
  the cheapest seam that allows it; the test wraps it to fail the Nth `Put`.
  This is the rare case where a production abstraction is justified by
  testability alone — and it's worth it, because "a crash anywhere resumes
  with exactly the missing work" is the system's central reliability claim
  and would otherwise be untested.
- **`Worker.ProcessOne` is exported for the same reason.** The integration
  suite must step the pipeline one job at a time to assert intermediate
  state (job pending after a fault, file missing, then present after
  retry). Racing against the polling loop would make those assertions
  flaky.
- **Concurrency assertions use real contention, not mocks.** The
  `SKIP LOCKED` test runs 8 goroutines against one queue and asserts every
  job is claimed exactly once; the idempotency test runs 8 concurrent
  creates with one key and asserts they collapse to a single transcript.
  Both exercise paths that only exist because of a race — the
  unique-violation recovery branch in `Store.Create` is unreachable
  sequentially, so a non-concurrent test would report coverage while
  proving nothing.
- **`SetupTest` truncates between queue tests.** Claim order depends on
  `next_run_at`, so a leaked pending job from an earlier test gets claimed
  first and makes assertions non-reproducible. Learned the hard way that
  suite-level isolation isn't enough for queue semantics.
- **Evals assert behavior, not wording.** Fact phrasing is the model's
  choice; the *information surviving* is what matters. So content is fuzzy
  matched (case-insensitive, several accepted synonyms) while the
  structured fields the router depends on — category and slug — are matched
  exactly. The negative assertions are the valuable ones: no unadopted
  assistant suggestion, no uncommitted speculation, no unresolved relative
  date. Each eval also runs its output through `ValidateFacts`, so a prompt
  regression that produces router-rejected facts fails loudly rather than
  silently reducing yield.
- **Two E2E failures on first run were test bugs, not app bugs.** I
  asserted against pretty-printed JSON (`"matches": []`) while the API
  emits compact JSON. Fixed by asserting on parsed structures instead of
  raw substrings — brittle string matching on a serialized shape is exactly
  the wrong thing to assert in a black-box test.

---

## M8 — Review & Polish

A full read-through of the finished system, findings triaged before any
edits. The interesting ones:

- **The provider ignored `stop_reason` entirely.** Two failure modes were
  reachable and both reported the wrong cause. A merge whose rewritten body
  exceeded `max_tokens` came back **truncated**; the no-loss validator then
  caught it (dropped markers) and logged "failed validation" — technically
  true, but it points at the merge model when the real cause is the token
  cap. A refusal returns HTTP 200 with empty content, which surfaced as
  "empty response". Both now produce specific errors. Worth noting the
  system degraded *safely* in both cases — the invariant did its job — it
  just described the failure wrongly, which is its own kind of bug.
- **grep over-reported `truncated` on an exact boundary.** Exactly 100
  matches with nothing left still set `truncated: true`, sending a client
  after a page that doesn't exist. Fixed by fetching one past the cap so a
  full page is distinguishable from a genuinely truncated one.
- **`files_scanned` counted files it skipped.** Incremented before the
  read, so an unreadable file inflated the number. Now counted after a
  successful scan.
- **`config` imported `llm`.** A low-level package depending on a domain
  package, purely to read one default constant. Since `NewAnthropic`
  already defaults an empty model, the import bought nothing and inverted
  the dependency direction — removed, with `main` resolving the default for
  its log line.
- **`transcripts.Store` and `objectstore.Tree` were constructed twice** —
  once in `NewServer`, once in `main` for the worker. Two things to keep in
  sync for no benefit. `bootstrap` now returns a `deps` struct that both
  entrypoints share, and `NewServer` takes its collaborators as arguments.
- **`Server` held a raw `minio.Client` + bucket solely for healthz.**
  Everything else went through `tree`. Added `Tree.Ping` and dropped both
  fields; the HTTP layer no longer knows the object store is MinIO.
- **Request logging existed only for failures.** A successful request left
  no trace, making "did that call even arrive?" unanswerable. Added a
  middleware logging method/path/status/duration, with `/healthz` at debug
  so a 2-second compose probe doesn't bury real traffic.
- **`.dockerignore` was missing**, so `.git` and `docs/` shipped to the
  daemon on every build and any doc edit busted the layer cache. Note it
  deliberately does *not* exclude `*.md` wholesale —
  `internal/objectstore/schema.md` is `go:embed`ed and excluding it would
  break the build. That trap is called out in the file itself.
- **The container ran as root.** Now runs as an unprivileged user; the
  process only makes outbound connections and reads its own binary.
- **README had no API reference.** The biggest documentation gap: a
  reviewer had to read a 430-line PRD to learn the endpoints. Added an API
  section with worked examples, an architecture sketch, a package table,
  and an explicit "deliberately not implemented" table so the cuts read as
  decisions rather than oversights.

Deferred by agreement, to discuss: the stale-lock branch's missing index,
the unimplemented §11 config knobs, and CI. Tracked as open items in
`TASKS.md`.

### Measuring grep instead of asserting about it

PRD §5 says list-and-scan is "fine at this scale" without saying where that
scale ends, so `TestGrepScalingCurve` puts a number on it: seed a real
MinIO bucket at 100 / 500 / 1k / 2.5k / 5k files and time both a matching
and a non-matching query. Results are in the README's Scale section.

Three things came out of it worth recording:

- **My estimate was wrong by ~5×, in the safe direction.** I predicted 2–5s
  at 1,000 files and "unusable beyond 5,000"; actual is **313 ms** and
  **1.6 s**. I had over-weighted per-file round trips — a small object over
  loopback is far cheaper than I credited. A reminder that "obviously
  O(n), therefore slow" is a claim about a constant factor nobody had
  measured.
- **The 100-match cap decouples matching queries from tree size.** Past
  1,000 files the hit and miss columns diverge sharply (444 ms vs 1,619 ms
  at 5,000) because the early `break` stops the scan. So the practical
  ceiling is set by *misses*, which are common in real use (typos, probing
  for a fact that isn't there) — the number to quote is the miss column,
  not the friendlier one.
- **It reorders the scaling risks.** grep drops from second to third place;
  the tree listing shipped in every extraction and merge prompt is the
  first thing that actually hurts, and it hurts on cost rather than
  latency. That is the one I would fix first if the tree grew, which is
  not where I would have looked without the measurement.

The test asserts only that a full scan stays under a generous ceiling, so
it fails loudly if grep ever becomes accidentally quadratic, without being
brittle about absolute timings on different hardware.

---

## M9 — Multi-user partitioning for parallel worker extraction

Prompted by a question during M8 wrap-up: the worker is serial by design
(M5) because two workers writing the *same* memory file would race with no
compare-and-swap available. But that constraint is about *shared* memory
files, not jobs in general — real transcript load is naturally spread
across many users, not concentrated on one. Scoping jobs by `user_id`
means different users' jobs touch disjoint object-store prefixes and
disjoint rows, so processing them concurrently is safe by construction,
with no CAS needed. This is exactly the extension point PRD §12 already
named (`users/{id}/...` prefix + user scoping in the schema) — this
milestone implements that specific point, not general multi-tenancy or
auth (`user_id` stays trusted/client-supplied everywhere, same posture as
the rest of the project).

- **`user_id` is a required transcript field, `self_role` is a separate,
  optional one.** A transcript can legitimately involve multiple
  speakers (a meeting, a group chat); `user_id` answers "whose memory
  tree receives the output," not "who is talking." Putting `user_id` on
  individual messages (so one ingestion fans facts out to N people's
  trees) was considered and rejected: it would require multi-lock
  ordering to avoid deadlock between two jobs sharing participants, a
  richer extraction response schema, and `apply.go` writing across N
  trees per job — disproportionate scope for this pass. Each person who
  wants their own facts from a shared conversation submits their own
  copy instead (own `user_id`, own `self_role`); one job still touches
  exactly one user.
- **`self_role` relabels roles before the prompt, never inside it.**
  `internal/llm/prompts.go`'s extraction prompt is reproduced verbatim
  from PRD §9 specifically so §10's evals keep scoring the same
  instructions — interpolating a `{self_role}` placeholder into that text
  would be exactly the kind of "improvement" that invalidates the
  fixtures. Instead, `toLLMTranscript` relabels every message whose role
  matches `self_role` to `"user"` and everything else to `"assistant"`,
  reusing the prompt's existing, eval-verified "assistant's statements
  are excluded unless the user adopted them" rule as the generic
  "not-self, unless adopted" rule it was already halfway to being. The
  persisted `messages.role` (`"Alice"`, `"Bob"`, ...) is read, never
  rewritten.
- **`self_role` defaults differently for the two ingestion shapes, and
  that default closes an earlier open question.** Structured `messages`
  default to `"user"` (today's pre-existing, unenforced convention — zero
  behavior change for existing two-party transcripts). The `{"text":
  ...}` shorthand defaults to `"text"`, the literal role it already
  assigns its one message. Before this, a `{"text": ...}` ingestion's
  lone message matched neither "user" nor anything the prompt recognized
  as self — very likely why an earlier real-Anthropic test run against a
  pasted TED-talk transcript returned `{"facts": []}`. Under the new
  default it unambiguously relabels to `"user"`.
- **Same-user concurrency is a non-blocking advisory lock, not a
  blocking one.** `pg_try_advisory_lock`, not the blocking
  `pg_advisory_lock` `internal/db/migrate.go` uses for its single
  migration lock: a blocking wait would stall a worker process on a lock
  that might clear in milliseconds, when it could instead go claim a
  different (unlocked) user's job immediately. Losing the race is
  contention between healthy workers, not a processing failure, so the
  new `Requeue` (as opposed to `Reschedule`) puts the job back with no
  backoff and undoes `Claim`'s `attempts++` — burning retry budget on
  ordinary scheduling contention would be wrong.
- **`user_id` is a body field on writes but a URL path segment on
  reads.** The first draft used a `?user_id=` query parameter on reads
  (symmetric with the write-side body field, and it doesn't require
  touching `internal/memtree.ValidatePath` at all). Changed to
  `/memories/{user_id}/{path...}` and `/memories/{user_id}/grep` at the
  user's explicit request. This still doesn't touch `ValidatePath`:
  `{user_id}` is its own route segment ahead of the logical-path
  wildcard, so the validator only ever sees the same logical path it
  validated before; the physical-path translation stays isolated to
  `objectstore.UserPath` at the object-store boundary.
- **An empty `user_id` path segment doesn't reach the handler's own
  validation.** `GET /memories//grep` is cleaned by `net/http.ServeMux`
  to `/memories/grep/` *before* route matching, which the
  `{user_id}/{path...}` wildcard then matches with `user_id="grep"` — a
  301 redirect, not the expected `422 missing_user_id`. Not a security
  issue (worst case is an empty listing for a nonexistent user), but
  surprising enough to pin with a test
  (`TestEmptyUserIDSegmentRedirectsAtTheRouter`) rather than leave
  implicit.
- **The goroutine-based parallelism test is a faithful proxy for real
  separate processes, not an approximation.** `pg_try_advisory_lock` is
  scoped to the Postgres *session* (the pooled connection) a caller
  holds, not to the calling OS process — Postgres cannot tell the
  difference between two goroutines on one pool and two worker processes
  each with their own pool. `user_parallelism_test.go` runs several
  `*worker.Worker` instances as goroutines racing the real `Queue`
  against real Postgres, which exercises identical locking behavior to
  `docker compose up --scale worker=N` — run live as the direct
  counterpart during development, parsing worker logs to confirm both
  directions (cross-user overlap, same-user non-overlap) instead of
  asserting on the first request/response and stopping there.
- **Left open:** an `Idempotency-Key` reused across two different
  `user_id`s isn't addressed — same-hash-plus-same-key would currently
  replay the *original* user's transcript across a tenant boundary. Same
  bucket as `GET /transcripts/:id` staying unscoped (transcript IDs are
  unguessable ULIDs, and the agreed scope for this milestone was the
  memory-tree reads specifically).

---

## M10 — Third-party attribution in multi-party transcripts

Found by testing M9's `self_role` against a real model rather than trusting
the design: given a transcript where `self_role: "Alice"` and the other
speaker (`Bob`) discloses durable facts about himself (moving cities, an
upcoming birthday), the facts either got dropped entirely, or got written
into *Alice's own tree* with the subject stripped out — `"Moving to New
York in early August 2026."`, no mention of Bob. Read back cold, that
reads as Alice's own move. Saved as `examples/alice-thirdparty-info.json`
so this is a standing regression check, not a one-off finding.

**Root cause**: M9's `toLLMTranscript` relabeled every non-self speaker to
the literal role `"assistant"`, reusing the extraction prompt's existing
"exclude the assistant's statements unless adopted" rule as the generic
"exclude third parties unless adopted" rule. That erased *which* third
party the content was about, and the PRD's prompt (§9) was written
assuming the only non-user speaker is an AI assistant with no life of its
own worth recording facts about — a framing this project's actual use
case doesn't match. As the user put it: *"Almost all the transcripts fed
into the system will be between actual people, not an AI assistant."*
That's a correction to a premise the PRD itself carried in, not just a
missed edge case, so it's fixed at the premise rather than patched around.

**The fix, two parts:**

1. **`internal/worker/worker.go`'s `toLLMTranscript`**: only the speaker
   matching `self_role` gets normalized to `"user"` now; everyone else
   keeps their original role/name (`"Bob"`, not `"assistant"`). One line
   (`role := m.Role` instead of `role := "assistant"`). Zero behavior
   change for the two cases this doesn't apply to: a normal two-party
   `user`/`assistant` chat already has `"assistant"` as the other role
   literally, and the `{"text":...}` shorthand has only one message — so
   every existing eval fixture and the whole non-multi-party test surface
   is unaffected by construction, not just by re-testing it.
2. **`internal/llm/prompts.go`'s `extractionPromptTemplate`** — no longer
   PRD §9 verbatim, a deliberate tracked deviation:
   - `EXTRACT` gains: *"Facts another speaker in the conversation shares
     about themselves — attribute these to that speaker by name, not to
     the user."*
   - `DO NOT EXTRACT`'s assistant-suggestions bullet reworded from
     *"The assistant's suggestions or statements"* to *"Suggestions or
     proposals from an AI assistant or another speaker that the user has
     not committed to"* — still excludes an unadopted proposal from
     either an AI or a real person, but no longer also excludes a real
     person's own durable facts about themselves.
   - `internal/llm/stub.go`'s default extraction path updated to match:
     it filtered on `role == "assistant"` before, now filters on
     `role != "user"` (the actual invariant `toLLMTranscript` now
     guarantees). The stub deliberately does *not* attempt the new
     "attribute a third party's fact to them" judgment call itself — that
     needs real extraction quality, not deterministic plumbing, so this
     new capability is real-model-only, same posture as everything else
     the stub simplifies.

**Verified, not assumed:**
- Full eval suite re-run (`-tags eval`, real API): **6/6 pass**, including
  the adversarial fixture that specifically checks an unadopted AI
  suggestion (CockroachDB) stays excluded — confirms the reworded DO NOT
  EXTRACT bullet didn't loosen the original guarantee.
- `examples/alice-thirdparty-info.json` re-run against the fixed
  pipeline: Bob's move now lands in `people/bob.md` (*"Bob is moving to
  New York"*, correctly attributed), and his previously-dropped birthday
  fact now survives too, correctly date-resolved:
  `events/2026-08-bob-birthday.md` → *"Bob's birthday is the first week
  of August 2026, right before his move to New York."* A near-duplicate
  fact with an invalid slug (`"bob B"`) was caught by validation and
  surfaced as a warning rather than corrupting anything — the no-loss
  guarantee held under real model noise again.

---

## M11 — Self identity, not the generic "user" label

Immediate follow-up to M10, found the same way: running a multi-party
example and reading the result. `examples/alice-team-meeting.json`
produced *"User and Bob planned dinner for Friday August 7, 2026"* — Bob
kept his name, but Alice's own fact used the generic label "User." Root
cause was symmetric with M10's: `toLLMTranscript` still force-relabeled
whichever speaker matched `self_role` to the literal string `"user"`, so
the model never saw Alice's actual name anywhere in the transcript for
her own turns. Beyond the awkward prose, this was a real functional gap
too — grepping her own tree for her own name would surface nothing about
herself, only third parties, since only *their* names survived.

**The fix**: stop relabeling self too. `llm.Transcript` gained a
`SelfName` field; `toLLMTranscript` sets it to `self_role` whenever
that's an actual name (not the built-in `"user"`/`"text"` conventions,
which already match the prompt's own vocabulary and need no help).
`internal/llm/prompts.go`'s `formatTranscript` prepends a bracketed
identity line to the `{transcript}` *data* slot when `SelfName` is set —
e.g. `[Alice is the person this memory file belongs to. Wherever the
instructions above say "the user," they mean Alice.]` — telling the
model who "the user" refers to without erasing anyone's name from the
conversation. Because this lives in the data slot, not
`extractionPromptTemplate`'s instructional text, the default two-party
`user`/`assistant` convention and the `{"text":...}` shorthand render
byte-identical to before M11 (`SelfName` empty, no annotation added) —
zero risk to the already-pinned eval fixtures for the dominant use case.
`internal/llm/stub.go` was updated the same way as M10 required: it now
reads `t.SelfName` (falling back to `"user"`) instead of assuming self is
always literally `"user"`.

**Verified, not assumed:**
- Full eval suite re-run (`-tags eval`, real API): **7/7 pass** — the 6
  from M10 unchanged (including `TestEval_RichConversation`, whose
  default two-party transcript still correctly says *"Willow is **the
  user's** dog"*, confirming the annotation genuinely doesn't fire for
  that path), plus a new fixture,
  `TestEval_MultiPartySelfNameNotGenericUser`, asserting a named
  `self_role` fact uses the real name and never falls back to "User".
  That fixture's real output: *"Alice got a new puppy named Scout, a
  golden retriever"* and *"Bob is training for a half marathon in
  October 2026"* — both attributed by name.
- Re-ran the exact scenario that produced the original bug report
  (Bob proposes, Alice adopts) against the live pipeline: now produces
  *"Alice is meeting Bob for coffee on Saturday morning, August 15,
  2026"* instead of "User and Bob...".
- `TestSelfRoleAttributesFactsToTheRightSpeaker` (e2e) re-run against the
  stub provider specifically — confirms the stub's `SelfName`-based
  self-detection still works now that relabeling no longer does it for
  the stub either.

---

## M12 — Rule collision (proposal vs. self-disclosure) and redundant facts

Found by asking a straightforward question after M10/M11 shipped: read
through everything ingested so far and check whether the prompts need
tweaking. Two real, evidence-backed issues turned up.

**Issue 1 — the M10 EXTRACT bullet and the pre-existing DO NOT EXTRACT
proposal rule overlap.** In the team-meeting example, Chris proposes
switching to Linear; Alice declines. The result was two unlinked files:
`people/chris.md` ("Chris proposed switching the project tracker to
Linear") and `knowledge/linear-migration.md` ("Alice declined to
migrate..."). "Chris proposed X" is simultaneously *a fact Chris shared
about himself* (satisfies M10's EXTRACT bullet) and *an unadopted
proposal* (satisfies the pre-existing DO NOT EXTRACT bullet) — the model
resolved the ambiguity by extracting it under Chris, fragmenting one
decision across two files with no cross-link, which is exactly what the
merge prompt's own cross-link rule exists to prevent.

Fixed by narrowing the EXTRACT bullet to *"durable personal facts (not
proposals or suggestions)"* and adding one sentence to the DO NOT EXTRACT
proposal bullet: *"This applies no matter who is proposing, even when
recording facts about that speaker."* The DO NOT EXTRACT side technically
already covered this (it already said "another speaker"), but the
EXTRACT bullet gave the model competing grounds to justify extracting it
anyway; narrowing that bullet closes the loophole without touching the
DO NOT EXTRACT rule's already-correct wording.

**Issue 2 — redundant facts within a single extraction, on fresh
files.** `marcus/profile.md` had *"Works as a backend engineer... at
Northwind"* and *"Works mostly in Go as a backend engineer"* as separate
lines; `textshorthand-check/profile.md` had a promotion fact and a fully
implied *"Works at Vantage Robotics"* line. The DO NOT EXTRACT rule
already covering this — *"Anything already implied by a stronger
extracted fact"* — was the only bullet in that list with no worked
example, unlike its siblings, and wasn't being applied reliably. This
only surfaces on **fresh** files: merge's SKIP-duplicate handling only
applies when merging into an *existing* file, so a single extraction
call has no self-consistency check across its own output. Fixed by
giving the rule the same example-based treatment as the others: *"(e.g.
'works at Acme' once 'promoted to senior engineer at Acme' is already
captured)."*

**Verified, not assumed:**
- Two new eval fixtures. `TestEval_ThirdPartyProposalNotRecordedAsTheirOwnFact`
  reproduces the Chris/Linear scenario directly; `TestEval_NoRedundantImpliedFacts`
  reproduces the redundant-profile-fact scenario. Full suite: **8/8 pass**,
  no regressions on the 6 pre-existing fixtures.
- The misattribution fixture isn't airtight — during test refinement, one
  run out of roughly a dozen still recorded Chris's proposal alongside his
  genuine fact. Re-run 5 times consecutively afterward with zero repeats.
  Documented honestly rather than smoothed over: a prompt-wording fix
  measurably reduces a bad pattern, it doesn't mathematically guarantee
  a probabilistic model never produces it — the same caveat implicit in
  every eval in this suite, made explicit here because it was actually
  observed.
- Initial version of the eval fixture used softer phrasing for Alice's
  decline ("Maybe later, let's not deal with tool migrations right
  now"), which the model consistently judged as not durable enough to
  record on its own (consistent across 3 runs) — not a prompt bug, just
  a genuinely weak, deferral-shaped statement failing "THE BAR" the same
  way it's supposed to. Strengthened to a clearer decision-with-reason,
  matching the style of the existing adversarial fixture, once it was
  clear the softer phrasing was testing the wrong thing.

**Issue 3 — `events` is append-only in code, so a category mistake there
compounds silently.** Marcus's marathon file, built from two separate
ingestions (his personal transcript, then a team-meeting transcript
where he mentions the same marathon again), ended up with near-duplicate
lines: *"Marcus is taking two weeks off in October 2026 to run the
Chicago marathon"* and *"...for the Chicago marathon"* — same fact,
reworded, both kept. Not a merge-quality bug: `events/` is hardcoded
append-only in `internal/worker/apply.go` specifically to *avoid* a
merge call, so there's no dedup safety net for this category at all, by
design. The actual problem is upstream — an evolving personal commitment
("training for a marathon," "taking time off for it") was categorized as
a one-time dated `event` rather than an ongoing `project`, the category
that actually gets merge/dedup treatment.

Fixed by narrowing the `CATEGORIES` section's `events` line: *"a
discrete, one-time occurrence tied to a specific date... an evolving
plan or commitment (e.g. training for a race) belongs under projects
instead, even if it has a target date."*

**Verified, not assumed:**
- New eval fixture, `TestEval_EvolvingCommitmentRoutesToProjectsNotEvents`,
  reproduces the exact marathon-training statement and asserts the
  category is `projects`. **3/3 clean runs**, identical slug
  (`projects/chicago-marathon-2026`) every time.
- Full suite re-run at **9/9 pass**. One run mid-session showed multiple
  unrelated failures at once (including fixtures that had just passed
  individually) — diagnosed as API rate-limiting from many rapid
  back-to-back real calls during this same testing session, not a
  regression: every failing test passed cleanly in isolation, and the
  full suite passed cleanly again after a short pause. Noted here rather
  than silently rerun-until-green, since "why did this fail" deserves an
  answer even when the answer is "it didn't, really."
- Live re-verification: wiped and reseeded all of `examples/` fresh.
  `people/chris.md` now contains only his genuine disclosure — no
  Linear proposal; the decline decision lives in `projects/project-tracker.md`,
  correctly attributed to Alice with her reason. Both `marcus/profile.md`
  and `textshorthand-check/profile.md` now consolidate into one clean
  fact each instead of two redundant/overlapping ones.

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
- **A losing racer's error-recovery query must release its transaction's
  connection first.** CI's `TestConcurrentSameKeyYieldsOneTranscript`
  (M1's idempotency-key race test, 8 concurrent racers) hung until the
  10-minute test-binary timeout killed it, taken down as a deadlock, not
  a flake. Root cause: when `Store.Create`'s INSERT loses the
  idempotency-key race (`23505` on `transcripts_idempotency_key_uniq`),
  it re-queries via `s.findByIdempotencyKey`, which runs on `s.pool`
  directly — a second, independent connection — while the losing
  transaction's own connection was still checked out (`defer
  tx.Rollback` only fires when `Create` returns). Postgres also aborts a
  transaction after a failed statement, so the transaction's connection
  couldn't be reused for the recovery query even if we'd tried. Once
  enough concurrent racers exceeded the pool's `MaxConns` (pgx defaults
  to `max(4, NumCPU)`, small on CI runners), every connection ended up
  pinned by a losing transaction waiting on a connection that only frees
  when another losing transaction rolls back — all of them stuck the
  same way. Reproduced locally by pinning the test pool to
  `pool_max_conns=4` (same test passed unconstrained on a
  higher-core-count machine, which is why it hadn't surfaced before
  CI). Fixed by calling `tx.Rollback(ctx)` explicitly before the
  recovery query, releasing the connection first. General rule: any
  error-recovery path that runs a follow-up query outside the current
  (now-aborted) transaction must release that transaction's connection
  before acquiring another one.
