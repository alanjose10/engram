# engram

A service that ingests conversation transcripts, extracts durable memories
with an LLM, stores them as a navigable file tree in object storage, and
exposes unix-style read operations (`ls`, `cat`, `grep`) over REST.

**Documentation map**

| File | What it is |
|---|---|
| `docs/memory-wiki-prd.md` | The original design spec. Kept **as written** — it is the record of what was designed, not what shipped. |
| `DECISIONS.md` | Why the code looks the way it does, including **every deliberate deviation from the PRD** and the reasoning. Read this alongside the PRD. |
| `TASKS.md` | Milestone-by-milestone build status. |

## How it works

```
POST /transcripts ──► Postgres (transcripts, messages, jobs)
                            │
                     Worker claims a job (SELECT … FOR UPDATE SKIP LOCKED)
                            │
                  1. Extract (LLM)  ──► checkpoint to jobs.extraction_result
                            │
                  2. Route (pure code, no LLM) ──► facts grouped by target file
                            │
                  3. Apply per file: ledger check → fresh-render / events-append
                     / merge (LLM) → validate invariants → PUT
                            │
                        MinIO (the memory tree)
                            ▲
GET /memories/… (ls · cat · grep) ───┘
```

Two ideas carry most of the design:

- **Transcripts are the system of record.** The memory tree is derived, so it can be rebuilt from transcripts if prompts or schema improve.
- **Reliability comes from checkpoints, not transactions across systems.** An extraction checkpoint plus a per-file `source_transcripts` ledger means a crash anywhere resumes with exactly the missing work — no duplicate facts, no lost ones.

Package layout:

| Package | Responsibility |
|---|---|
| `internal/transcripts` | Ingest domain: request validation, idempotency hashing, Postgres store. No `net/http`. |
| `internal/memtree` | Memory-file format: path/slug rules, front-matter, provenance markers, fresh-file rendering. Pure. |
| `internal/llm` | `Extractor`/`Merger` interfaces, the §9 prompts, fact validation, and providers (`stub`, `anthropic`). |
| `internal/worker` | The pipeline: job queue, routing, apply, merge invariants. |
| `internal/objectstore` | MinIO wrapper + the memory tree's read/write surface. |
| `internal/httpapi` | HTTP handlers only — a thin adapter over the packages above. |

## Design notes

**A monolith, on purpose.** `api` and `worker` are two subcommands of one binary, sharing one codebase
and one Postgres/MinIO — run together (`app all`) or as separate processes (`app api` + `app worker`).
For this scale this is sufficient and `worker` can scale out independently (`--scale worker=N`)
without any of this changing.

**Postgres as the job queue** `jobs` is a plain table claimed via `SELECT ... FOR UPDATE SKIP LOCKED`,
inserted in the same transaction as the transcript it belongs to — keeps it simple. This holds up to
thousands of jobs/sec; past that, we can split this into separately-deployed services and have a
message queue in between. A transactional outbox pattern can be used to guarantee no events are lost.

## Run it (Docker, one command)

```
docker compose up --build
```

This starts four services: `postgres`, `minio`, `api`, `worker`. On boot,
`api`/`worker` each apply DB migrations and ensure the MinIO bucket +
`_schema.md` exist — no manual setup step required.

Check it's up:

```
curl http://localhost:8080/healthz
# {"status":"ok","checks":{"database":"ok","object_store":"ok"}}
```

Other useful commands:

```
docker compose up --build -d     # detached
docker compose logs -f api       # follow api logs
docker compose logs -f worker    # follow worker logs
docker compose down              # stop, keep data volumes
docker compose down -v           # stop and wipe postgres/minio data
```

MinIO console (browse the bucket in a UI): http://localhost:9001
(login: `engram` / `engram123`, from `docker-compose.yml`)

## Run it locally (no Docker)

Requires Go 1.25+ and Postgres/MinIO reachable — the simplest way to get
those is to start just the infra services from compose:

```
docker compose up postgres minio -d
```

Then, from the repo root:

```
cp .env.example .env
set -a && source .env && set +a
go run ./cmd/app all
```

`app all` runs the API server and worker in a single process. To run them
as separate processes instead:

```
go run ./cmd/app api
go run ./cmd/app worker
```

## API

All errors share one envelope: `{"error": {"code": "...", "message": "...", "field": "..."}}` (`field` omitted when not applicable). `422` validation · `404` not found · `409` conflict.

### Ingest

**`POST /transcripts`** — structured messages, or `{"text": "..."}` shorthand for pasted notes.

```bash
curl -X POST localhost:8080/transcripts -d '{
  "user_id": "alice",
  "conversation_id": "conv_8f2a",
  "occurred_at": "2026-07-14T18:30:00Z",
  "messages": [
    {"seq": 1, "role": "user", "content": "Moving to Berlin in September for a job at Acme"},
    {"seq": 2, "role": "assistant", "content": "Congrats!"}
  ],
  "metadata": {"source": "claude"}
}'
# 201 {"id":"tr_01KY…","status":"pending","created_at":"2026-07-29T…"}
```

`user_id` is required — it's whose memory tree the extracted facts land in. A transcript with more
than two speakers (a meeting, a group chat) can also set `self_role` to the name of the speaker who
*is* `user_id` — e.g. `"self_role": "Alice"` when messages carry `"role": "Alice"` / `"role": "Bob"`
so extraction knows which speaker is the account owner. Their own statements get extracted normally;
a third party's own durable statements about themselves (e.g. Bob mentioning he's moving) get attributed
*to Bob* under `people/bob.md` rather than merged into Alice's own facts or dropped — only their
unadopted suggestions/proposals stay excluded. Omit `self_role` for a normal two-party `user`/`assistant`
conversation; it defaults to `"user"` (or `"text"` for the `{"text": ...}` shorthand).

Send an `Idempotency-Key` header to make retries safe: same key + same payload replays the original;
same key + different payload is a `409`. The hash is computed over a *canonicalized* body, so reordered
JSON keys still replay rather than conflict. (This can be a future improvement)

Limits: body ≤ 256 KB, per-message content ≤ 100 KB, metadata ≤ 16 KB, `seq` values unique.

**`GET /transcripts/{id}`** — envelope plus job-derived `status` (`pending` · `processing` · `completed` · `completed_with_warnings` · `failed`)
and `memory_files_written`. Add `?include_messages=true` to inline messages.

**`GET /transcripts/{id}/messages?after=&limit=`** — cursor-paginated by `seq`.
Returns `next_cursor` / `has_more` / `total`. (Cursor, not offset — see `DECISIONS.md`.)

**`POST /transcripts/{id}/retry`** — resets a `failed` job to `pending`. `409 job_not_failed` if it isn't failed.

### Read the memory tree

**`GET /memories/{user_id}/{path...}`** — one route, unix-flavored: a directory lists, a file cats.
`{user_id}` scopes every read to that user's tree, the same isolation boundary ingestion writes into.

```bash
curl localhost:8080/memories/alice/                      # ls alice's root
curl localhost:8080/memories/alice/people                 # ls a category
curl localhost:8080/memories/alice/people/willow.md       # cat (text/markdown)
```

`cat` strips front-matter and provenance markers by default — **this stripped view is the canonical
line-number space that grep agrees with**. Options: `?provenance=true` keeps the `^tr_… @date`
markers (not line-number-stable); `?format=json` (or `Accept: application/json`) returns `{path, updated_at, source_transcripts, content}`.
`?recursive=true` on a directory walks the subtree.

**`GET /memories/{user_id}/grep?q=&path=&ignore_case=&regex=`** — substring by default; `regex=true`
opts into RE2 (invalid pattern → `422 invalid_regex`). `path=` scopes to a subtree. Capped at 100
matches with `truncated`. An empty result is `200` with `matches: []`, never a `404`.

```bash
curl 'localhost:8080/memories/alice/grep?q=berlin&ignore_case=true'
# {"query":"berlin","matches":[{"file":"projects/berlin-move.md","line_number":3,
#   "line":"- Moving to Berlin in September 2026","updated_at":"…"}],
#  "files_scanned":6,"truncated":false}
```

Because grep reports line numbers in the same space `cat` renders, `grep` → `cat` → jump-to-line lines up.

**`GET /healthz`** — DB + object-store reachability. `200` or `503`.

## Development

```
go build ./...
go vet ./...
gofmt -l .
```

## Running tests

```
go test ./...                                           # 1. unit — no Docker, no network, no API key
go test -tags integration ./internal/integration/       # 2. integration — needs Docker
go test -tags e2e ./internal/e2e/                       # 3. end-to-end — needs a running stack
LLM_API_KEY=sk-... go test -tags eval ./internal/llm/   # 4. real model, costs money
```

| Layer | Scope | Requires |
|---|---|---|
| **Unit** | Pure logic: path/slug validation, front-matter round-trip, provenance parse/strip, routing, request validation, idempotency hashing, the no-loss merge invariant, grep matchers | nothing |
| **Integration** | Components against real Postgres + MinIO via testcontainers: ingest transaction atomicity, idempotency semantics (incl. an 8-way concurrent same-key race), `SKIP LOCKED` claiming under concurrent workers, stale-lock reaping, backoff scheduling, and a **crash-replay** test that faults the object store mid-job and asserts the retry writes exactly the missing file | Docker |
| **E2E** | The stack as a black box over HTTP — ingest → poll → read back via ls/cat/grep, raw-text path, idempotency, error envelopes | `docker compose up -d` |
| **Evals** | Prompt quality against a real model: 7 extraction fixtures (rich conversation, all-chitchat, adversarial suggestions/speculation, multi-party self-naming, third-party proposal vs. self-disclosure, no redundant implied facts, evolving-commitment categorization) + 3 merge fixtures (APPEND, UPDATE-with-contradiction, SKIP-duplicate). Fuzzy match on fact content, exact on category/slug | `LLM_API_KEY` |

E2E against a non-default port:

```
API_PORT=18080 docker compose up -d --build
ENGRAM_BASE_URL=http://localhost:18080 go test -tags e2e ./internal/e2e/
```

`.github/workflows/ci.yml` runs unit + integration + e2e on every push/PR. The evals are deliberately
excluded from CI-on-every-commit: they cost money and are non-deterministic.

## Deliberately not implemented

Cuts made on purpose, each with a known upgrade path. Listed so their absence reads as a decision rather than an oversight — the reasoning is in `DECISIONS.md`, the upgrade paths in PRD §12.

| Not implemented | Why, and what it would take |
|---|---|
| **Auth** | `user_id` is a trusted, client-supplied value everywhere — no real authentication. The multi-tenancy extension point itself *is* now implemented, though: a required `user_id` per transcript, a `users/{id}/` object-store prefix, `/memories/{user_id}/...` on reads, and a `self_role` field for per-speaker fact attribution within a multi-party transcript. See `DECISIONS.md`. |
| **`Idempotency-Key` scoped per user** | `idempotency_key`'s uniqueness is currently global, not per `user_id`. Two different users picking the same key value can collide: same key + matching payload hash resolves as a replay and hands the second user back the *first* user's transcript ID — a cross-tenant leak, not just a false conflict. Fix is a composite `UNIQUE (user_id, idempotency_key)` constraint (migration + a `userID` param on `findByIdempotencyKey`) instead of the current single-column one; `idempotency_key` stays nullable so most requests are unaffected. |
| **Worker concurrency > 1 within one process** | `Worker.Run()` is still single-goroutine-per-process — there's no `WORKER_CONCURRENCY` goroutine pool. *Across* processes, `docker compose up -d --scale worker=N` is safe: jobs are scoped by `user_id` (disjoint object-store prefixes, no shared mutable state), and same-user contention is serialized by a per-user Postgres advisory lock rather than by conditional PUTs. See `scripts/demo-scale.sh` and `DECISIONS.md`. |
| **OpenAI provider** | Satisfies the same two-method interface as the Anthropic one, so building it is mechanical rather than instructive. `internal/llm/provider.go` returns an explicit not-implemented error rather than failing obscurely. |
| **Chunked / streaming ingestion** | Body caps (256 KB) are set by what one extraction call can swallow. The designed path is `POST /transcripts` → `POST /:id/messages` → `POST /:id/finalize`. |
| **Grep indexing** | List + download + scan is O(files) per request. Measured comfortable to ~2,500 files (see [Scale](#scale)); beyond that, index contents on write into Postgres full-text behind the same endpoint. |
| **Prompt caching** | The natural static-prefix split is blocked by `{occurred_at}` being interpolated mid-instructions; restructuring changes the prompt, so it needs an eval run first. TODO in `internal/llm/prompts.go`. |
| **MCP server** | `memory_ls` / `memory_cat` / `memory_grep` as MCP tools is the natural next step — the read API is already shaped for it, and `_schema.md` makes the tree self-describing to any agent that mounts it. |
| **Memory hygiene over time** | No size-triggered file splits, promotion of `knowledge/` topics into `projects/`, lint pass, or stale-fact pruning. |

