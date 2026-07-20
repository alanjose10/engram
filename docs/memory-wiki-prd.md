# Memory Wiki — Design Document / PRD

A service that ingests conversation transcripts, extracts durable memories with an LLM, stores them as a navigable file tree in object storage, and exposes unix-style read operations (ls, cat, grep) over REST.

---

## 1. Overview & Goals

**What it does:** Clients POST transcripts. A background pipeline extracts memorable facts via an LLM and writes them into a markdown file tree in object storage, merging intelligently with existing memories. Clients read the tree through filesystem-flavored REST endpoints.

**Design priorities (mapped to the evaluation rubric):**

- Reliability of the background pipeline: durable queue, checkpointing, per-file idempotency, safe retries.
- Memory quality: a deliberate tree schema, line-granular greppable facts, provenance, and an explicit append/merge/update policy.
- Clean API design with structured errors.
- A real testing pyramid, including prompt evals.
- Runs locally with one command; no cloud account required to review.
- Transcripts are the immutable system of record: the entire memory tree is rebuildable from them if prompts or schema improve (the rebuild operation itself is future work, §12).

**Non-goals for v1:** multi-tenancy, auth, streaming ingestion, chunked uploads, distributed workers. See §12.

---

## 2. Architecture

A single Go binary (monolith) with subcommands sharing one codebase:

```
app api      # HTTP server: transcript + memory endpoints
app worker   # background job processor
app all      # both in one process (local dev without Docker)
```

```
Client ──► Transcript API ──► Postgres (transcripts, messages, jobs)
                                  │
                            Worker (poll: FOR UPDATE SKIP LOCKED)
                                  │
                    Extract (LLM #1) ─ checkpoint to jobs.extraction_result
                                  │
                            Route (code)
                                  │
                    Apply per file: ledger check → Merge (LLM #2) or code append → validate → PUT
                                  │
                              MinIO (memory file tree)
                                  ▲
Client ──► Memory API (ls / cat / grep) ────┘
```

**Key decisions:**

- **No message broker.** The `jobs` table in Postgres is the queue (`SELECT ... FOR UPDATE SKIP LOCKED`). This makes job creation transactional with transcript ingestion (no "saved but never enqueued" race) and keeps the stack at two infrastructure services.
- **No inter-stage channels.** Each worker goroutine owns a job end-to-end (extract → route → apply as function calls). Durability comes from Postgres checkpoints, not in-memory hand-offs; per-job stages are sequential anyway, and the bottleneck is LLM latency.
- **Stage decomposition lives in packages** (`extractor`, `router`, `merger`), each independently unit-testable, not in process topology.
- **Worker concurrency is a config knob**, default 1 — and 1 is the designed posture: serial processing sidesteps concurrent read-modify-write on memory files entirely. CAS via conditional PUT is the documented upgrade path for concurrency > 1 (§8), not a present-tense feature.

---

## 3. Tech Stack

| Concern | Choice |
|---|---|
| Language | Go |
| HTTP router | chi (or stdlib net/http) — wildcard path routes needed for /memories |
| DB | Postgres via pgx; migrations via golang-migrate, applied at startup |
| Object store | MinIO (S3-compatible; reviewers need no cloud account), via minio-go |
| LLM | Anthropic or OpenAI behind a thin interface; provider is an env var |
| Testing | testify (assert + suite), testcontainers-go for integration tests |
| Orchestration | docker-compose: `api`, `worker`, `postgres`, `minio` — one `docker compose up` |

**LLM interface** — two implementations selected by config:

```go
type Extractor interface { Extract(ctx, Transcript, TreeListing) ([]Fact, error) }
type Merger    interface { Merge(ctx, FileBody, []Fact, TreeListing) (FileBody, error) }
```

1. `anthropic`/`openai` — real calls; JSON mode / structured output; temperature 0.
2. `stub` — deterministic canned outputs keyed by fixture. Powers all tests and keyless review.

---

## 4. Transcript API

### POST /transcripts

```json
{
  "conversation_id": "conv_8f2a",            // optional; stored + echoed, no logic in v1
  "occurred_at": "2026-07-14T18:30:00Z",     // event time; defaults to now() if absent
  "messages": [
    {"seq": 1, "role": "user", "content": "...", "occurred_at": "..."}
  ],
  "metadata": {"source": "claude", "tags": ["personal"]}   // free-form JSONB, size-capped
}
```

Also accepts `{"text": "..."}` for unstructured transcripts (meeting notes, pasted logs); normalized internally to a single message.

- Single Postgres transaction: transcript row + message rows + job row.
- Returns `201 {"id": "tr_...", "status": "pending", "created_at": ...}`.
- **Bitemporal:** `occurred_at` (client-supplied, backdatable, the only time the memory pipeline reasons about) vs `ingested_at` (server-set, immutable, operational only).
- **Idempotency:** optional `Idempotency-Key` header, stored with a unique index alongside `payload_hash`. Same key + same hash → `200` with the existing resource. Same key + different hash → `409`.
  - Known tradeoff: identical content POSTed twice *without* a key becomes two transcripts and duplicate facts; the merge SKIP rule (§9) degrades this gracefully (deduped lines, extra provenance).
- **Validation:** non-empty messages, `seq` values unique, body ≤ 256 KB, per-message content ≤ 100 KB (reject with `422`). The body cap is set by what one extraction call can swallow, not by transport limits; bigger transcripts arrive with chunked ingestion (§12).

### GET /transcripts/:id

Returns the envelope: id, times, metadata, `message_count`, and job-derived `status` (`pending | processing | completed | completed_with_warnings | failed`), plus `memory_files_written` (from `jobs.files_written`) once done. `?include_messages=true` inlines messages (if time permits; the paginated endpoint below is the baseline).

### GET /transcripts/:id/messages?offset=0&limit=100

Paginated by `seq` (immutable, ordered → stable pagination).

### POST /transcripts/:id/retry

Resets a `failed` job to `pending` (attempts counter cleared, `next_run_at` set to now). Cheap, high reliability signal.

### Error envelope (all endpoints)

```json
{"error": {"code": "empty_transcript", "message": "...", "field": "messages"}}
```

`422` validation, `404` not found, `409` idempotency conflict, `429/503` when rate-limited or LLM unavailable.

---

## 5. Memory Read API

One namespace where a path resolves to a directory (ls) or file (cat):

### GET /memories/{path...}

- **Directory** → ls: `{"path", "type": "directory", "entries": [{"name","type","size","updated_at"}]}`. Non-recursive by default; `?recursive=true` for the subtree (if time permits). `GET /memories/` lists the root. (Object-store "directories" are common prefixes; empty directories cannot exist.)
- **File** → cat: raw `text/markdown` body with front-matter and provenance markers stripped. This stripped view is the **canonical line-number space**, shared with grep. `?provenance=true` keeps markers (if time permits; explicitly not line-number-stable). `Accept: application/json` (or `?format=json`) returns `{path, updated_at, source_transcripts, content}`.
- Unresolvable path → `404` with the standard error envelope.
- Known tradeoff: one route serving JSON for directories and markdown for files is deliberate unix flavor; `Accept: application/json` is the escape hatch for clients that want uniformity.

### GET /memories/grep?q=...&path=...&ignore_case=true&regex=false

```json
{
  "query": "flat",
  "matches": [{"file": "projects/berlin-move.md", "line_number": 8, "line": "...", "updated_at": "..."}],
  "files_scanned": 6,
  "truncated": false
}
```

- Substring match by default; `regex=true` opt-in, pattern validated (`422 invalid_regex`). Go's RE2 engine is ReDoS-safe by construction.
- `path=` scopes to a subtree (`grep?q=anna&path=people`).
- Matches run against provenance-stripped lines; `line_number` refers to the default cat view (same stripped canonicalization), so grep → cat → jump-to-line lines up.
- Results capped (100) with `truncated: true`; empty result is `200`, not `404`.
- `grep` is a reserved name at the top level (enforced by the path validator).
- **Implementation: list + download + scan** in-process. Fine at this scale; indexing upgrade path in §12.
- **Consistency:** reads are eventually consistent w.r.t. in-flight jobs — grep during processing sees the pre-merge tree, as with real unix grep during a write.

---

## 6. Database Schema

```sql
CREATE TABLE transcripts (
    id               TEXT PRIMARY KEY,            -- ULID, "tr_" prefix
    conversation_id  TEXT,
    occurred_at      TIMESTAMPTZ NOT NULL,
    ingested_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    metadata         JSONB NOT NULL DEFAULT '{}',
    idempotency_key  TEXT UNIQUE,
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
                       CHECK (status IN ('pending','processing','done',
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
```

Notes:

- Processing status lives on `jobs`, not `transcripts` — a transcript is an immutable record; processing is a lifecycle. Reprocessing later = resetting a job, never mutating the transcript.
- `UNIQUE(jobs.transcript_id)` = one pipeline per transcript, enforced in DDL.
- **Transcripts live in Postgres, not the object store.** Keeps ingest single-transaction and pagination a SQL query; text transcripts are KB–low-MB (TOAST handles it). Blob-offload with a pointer is the documented upgrade path for huge/multimedia payloads, not the baseline. Conceptually: Postgres holds the system of record; the object store *is* the memory tree — each store has one job.

---

## 7. Memory Tree & File Format

### Tree schema — fixed top level, LLM-free below

Categories defined by the question they answer (questions don't overlap; topics do):

```
memories/
├── _schema.md          # The tree's own rules: categories, naming, file anatomy
├── profile.md          # Who is this person? (stable identity)
├── preferences/        # How do they like things done?
├── people/             # Who do they know? (one file per recurring person/pet)
├── projects/           # What are they working on? (threads with evolving state)
├── knowledge/          # What do they know/believe/have decided?
└── events/             # What happened / will happen? (dated, append-only)
```

- The LLM may create files (and subdirectories where a category needs them) below the fixed top level; it may never invent top-level directories.
- **`_schema.md`** — the schema published *inside* the tree as a static file, written at bucket init (borrowed from Karpathy's LLM-wiki pattern of making the schema a first-class layer). Makes the tree self-describing to any agent that mounts it (feeds the MCP story, §12) and is itself greppable. `_schema.md` is a reserved name like `grep`; the router never targets it.
- `knowledge/` doubles as the catch-all: never drop a memorable fact for lack of a category. (Promotion of ever-growing topic files into `projects/` is future work, §12.)
- **Naming:** lowercase kebab-case slugs; dates in filenames only under `events/` (`events/2026-09-berlin-relocation.md`); depth cap 3. Enforced by a code-side path validator that rejects non-conforming LLM output.
- **One home per fact.** Cross-reference by path (`see people/willow.md`) instead of duplicating — duplicated facts drift after updates and pollute grep. The merge prompt explicitly instructs cross-linking (§9).

### File anatomy

```markdown
---
path: projects/berlin-move.md
updated_at: 2026-07-15T10:04:22Z
source_transcripts: [tr_01J9X, tr_01JA2]
---

# Berlin move

- Moving to Berlin in September 2026 for a job at Acme ^tr_01J9X @2026-07-14
- Flat budget €1,500/month, must allow dogs (see people/willow.md) ^tr_01J9X @2026-07-14
- Viewed flat in Kreuzberg, too noisy, rejected ^tr_01JA2 @2026-07-18
```

- **One self-contained fact per line** — grep returns lines, so line = retrieval unit. Facts must survive out of context.
- **Inline provenance** `^transcript_id @occurred_at`: auditability, event-time conflict resolution, idempotency. Stripped by default in cat output.
- **Front-matter is entirely code-owned:** the service parses and reserializes `path`, `updated_at`, and `source_transcripts`; the merge LLM sees and returns only the body (§9).
- **`source_transcripts` is the per-file idempotency ledger** (see §8) — too load-bearing to be LLM-maintained, hence code-owned. Unbounded growth is a non-issue at this scale; documented fix is a `file_transcripts` DB table.

---

## 8. Pipeline & Reliability

Per job, one goroutine, end-to-end:

1. **Claim:** `SELECT ... WHERE (status='pending' AND next_run_at <= now()) OR (status='processing' AND locked_at < now() - interval '10 minutes') FOR UPDATE SKIP LOCKED` — SKIP LOCKED handles live contention; `locked_at` reaps dead workers; `next_run_at` keeps backed-off jobs out of the claim set.
2. **Extract (LLM #1):** messages stitched in `seq` order → structured JSON fact list (schema in §9). Skipped entirely if `extraction_result` is already set.
3. **Checkpoint:** persist the fact list to `jobs.extraction_result`. The plan is now frozen — retries replay it, never re-extract. (Prevents a re-run from routing facts differently and defeating per-file dedup; also makes retries token-free past this point.)
4. **Route (code, no LLM):** validate categories/slugs, group facts by target file against the current tree listing.
5. **Apply, per target file:**
   - Read current object.
   - Front-matter ledger already lists this transcript ID → **skip** (idempotent replay, zero tokens).
   - File absent → render fresh file in code (no LLM needed).
   - Target under `events/` → **append code-rendered lines** (the category is append-only by policy, so no LLM merge and no rewrite risk — the policy is enforced by construction).
   - Otherwise → **Merge (LLM #2)** with the policy table (§9); model returns the complete rewritten **body only** — front-matter (`path`, `updated_at`, ledger) is reserialized in code (whole-body rewrite over diffs: files are small by design; LLMs rewrite more reliably than they patch).
   - **Validate in code:** path legal, provenance markers on every fact line, and the **no-loss invariant**: every provenance marker (`^tr_...`) present in the old body appears in the new body — "supersede, never delete" as a checkable property.
   - **PUT** the object. With `WORKER_CONCURRENCY=1` (the designed default) writes cannot race. Scale-out path: CAS via conditional PUT — `If-Match` on update, `If-None-Match: *` on create (the create/create race needs covering too) — pending verification that the object-store target supports conditional writes (S3 itself only gained them in late 2024; MinIO support varies by version).
6. **Complete:** job → `done`, or `completed_with_warnings`.

**Failure policy:**

- Transient failures: job returns to `pending` with `attempts + 1` and `next_run_at = now() + backoff(attempts)` (exponential) — no in-process sleeping, so the goroutine is freed and the stale-lock reaper never fires on a healthy backoff. After `max_attempts=3` → `failed` with `last_error` stored; recoverable via `POST /transcripts/:id/retry`.
- Merge fails validation twice: facts are appended to the target file under `## Unmerged` with provenance; job → `completed_with_warnings`. Degraded-but-lossless beats silent loss.
- Empty/garbage transcript: empty extraction saved as the checkpoint; job completes. Retrying a boring transcript costs no tokens.

**Idempotency, summarized (two layers):**

- **Ingestion:** `Idempotency-Key` + payload hash → no duplicate transcripts.
- **Processing:** extraction checkpoint (phase 1: "result saved? skip") + per-file `source_transcripts` ledger (phase 2: "absorbed into this file? skip") → a crash anywhere resumes with exactly the missing work, no duplicates, no lost facts. Every step is transactional, checkpointed, or idempotent-per-unit.

---

## 9. Prompts

### Extraction prompt (LLM call #1)

Receives the tree *listing* (paths only — slug vocabulary against fragmentation) but never file contents; that separation keeps extraction judged on recall/precision and merge on edit quality, and each independently testable.

```
You extract durable memories from a conversation transcript. Your output
becomes lines in a personal memory wiki that will be searched and read
weeks or months later.

THE BAR: extract a fact only if it would plausibly still matter in a
future conversation. Ask: "would a helpful assistant want to know this
next month?"

EXTRACT:
- Stable identity facts (name, location, job, family, possessions)
- Preferences (communication style, tastes, tools, routines)
- People and pets that recur in the person's life, and their attributes
- Ongoing projects/threads and any change in their state
- Decisions made, and the stated reason
- Significant dated events, past or planned
- Stated opinions, beliefs, and areas of knowledge

DO NOT EXTRACT:
- Greetings, chitchat, meta-conversation ("can you repeat that")
- One-off logistics with no future relevance ("running 5 minutes late")
- The assistant's suggestions or statements — unless the user explicitly
  adopted one (then extract it as the user's decision)
- Speculation the user did not commit to ("maybe I should learn Rust")
- Anything already implied by a stronger extracted fact

WRITING RULES (each fact becomes one standalone searchable line):
- Third person, no pronouns without antecedents in the same fact
- One atomic fact per entry; split compound statements
- Resolve relative dates to absolute using the conversation date
  ({occurred_at}): "next month" → "August 2026"
- Under 200 characters; plain prose, no markdown

CATEGORIES (choose exactly one per fact):
- profile: stable identity of the person themselves (single fixed file;
  slug is ignored)
- preferences: how they like things done
- people: someone/something in their life (slug = that entity)
- projects: an ongoing thread with evolving state (slug = the thread)
- knowledge: domain facts, opinions, decisions not tied to a project
- events: a dated occurrence (slug = yyyy-mm-topic)

EXISTING MEMORY FILES (reuse these exact slugs when the fact belongs to
an entity that already has a file; create a new slug only if none fits):
{tree_listing}

CONVERSATION (occurred {occurred_at}):
{transcript}

Return JSON: {"facts": [{"fact","category","slug","occurred_at"}]}
If nothing meets the bar, return {"facts": []}.
```

- Per-fact `occurred_at` = transcript time always (what the merge policy compares); the referenced event's own timing lives inside the fact text ("Promoted in June 2026").
- Code-side validation after the call: category in enum, slug matches `^[a-z0-9-]{1,60}$` (ignored for `profile` — the router maps that category to the fixed `profile.md`), fact ≤ 200 chars per the prompt with hard rejection at 300 (the gap is tolerance, not a second limit), list ≤ 50 entries. Failures land in `jobs.warnings`, never silently dropped.

### Merge prompt (LLM call #2) — the policy table

```
You maintain a memory file. Below is its current body, and new facts
extracted from a recent conversation. Rewrite the complete body,
incorporating the new facts according to these rules:

| Situation | Action |
|---|---|
| New fact with no counterpart in the file | APPEND as a new line in the right section |
| New fact refines/extends an existing line | MERGE: rewrite that line richer; keep both provenance markers |
| New fact contradicts an existing line | UPDATE: the fact with the newer occurred_at (@date) wins. Fold the losing value into the winning line as "(previously ...)" or move it to a "## History" section. NEVER silently delete it. |
| New fact duplicates an existing line exactly | SKIP: add nothing, but append the new transcript id to that line's provenance |

Constraints:
- One fact per line; each line must be understandable out of context.
- Every line keeps its provenance markers (^transcript_id @occurred_at).
- When a fact mentions an entity that has its own file in the listing
  below, add a cross-link: "(see people/willow.md)".
- Do not remove or reorder unrelated lines.
- Do not invent facts not present in the input.

EXISTING MEMORY FILES (for cross-links only):
{tree_listing}

CURRENT FILE BODY:
{file_body}

NEW FACTS (from transcript {id}, occurred {date}):
{facts_json}

Return only the complete rewritten file body. No front-matter.
```

- The model never sees or writes front-matter — `path`, `updated_at`, and the `source_transcripts` ledger are reserialized in code (§7, §8).
- `events/` facts never reach this prompt: the router appends code-rendered lines (§8), so append-only is enforced by construction rather than requested of the model.
- The contradiction row is where bitemporality cashes out: "newer `occurred_at` wins," not "incoming fact wins" — a backdated transcript correctly loses to a newer stored fact and lands as history.
- Supersede, never delete: old values remain greppable and bad merges remain debuggable — and it is exactly what the no-loss invariant (§8) verifies mechanically.
- Known soft spot: the date comparison in the UPDATE row is delegated to the LLM; code cannot cheaply verify which value "won." Mitigated by supersede-never-delete keeping both values greppable, and covered by a merge eval fixture (§10).
- Three-layer reliability: policy in the prompt, invariants verified in code (§8 validation), `## Unmerged` fallback for the rest.

---

## 10. Testing Strategy

testify throughout (`assert`/`require`; `suite` with `SetupTest` truncating tables for integration suites). Stub LLM makes the entire pyramid runnable without an API key.

| Layer | Scope | Examples |
|---|---|---|
| **Unit** | pure code, no containers | path/slug validators; provenance parsing + stripping; front-matter reserialization; routing (facts → target files, `events/` to code-append); idempotency-ledger check; merge-output validation (no-loss provenance invariant); error envelope rendering; relative-date handling in fixtures |
| **Integration** (testcontainers: Postgres + MinIO) | components + real infra | ingest transaction atomicity; idempotency key semantics (200 / 409); SKIP LOCKED claiming under concurrent workers; stale-lock reaping; backoff scheduling via `next_run_at`; **crash-replay test:** fault-injection hook makes the object store error after the first file write — retry then writes exactly the missing file, no duplicates (deterministic, no process-killing) |
| **E2E** (docker-compose, stub LLM) | full stack, black box | ingest 2–3 fixture transcripts → poll status → assert resulting tree via ls/cat/grep endpoints; raw-text transcript path; failed-job → retry endpoint → success |
| **Prompt evals** (real LLM, behind a build tag / `-slow` flag) | AI quality | 3 extraction fixtures with hand-labeled expected facts: rich personal conversation; all-chitchat (expects `[]`); adversarial with relative dates (assistant suggests X, user ignores it; "next month" must resolve to an absolute date). Fuzzy match on fact content, exact on category/slug. Plus 3 merge fixtures — APPEND, UPDATE-with-contradiction, SKIP-duplicate — as (current body, new facts, expected behavior) triples. |

---

## 11. Operations & Local Run

- `docker compose up` — the single command. Services: `api`, `worker`, `postgres`, `minio`. Migrations apply at startup; MinIO bucket auto-created.
- Local dev without Docker: `go run ./cmd/app all` against compose-provided Postgres/MinIO.
- Config via env vars: `DATABASE_URL`, `S3_ENDPOINT/BUCKET/KEYS`, `LLM_PROVIDER=anthropic|openai|stub`, `LLM_API_KEY`, `WORKER_CONCURRENCY=1`, retry/backoff settings.
- `GET /healthz` — DB + object store reachability.
- Structured logs with `transcript_id`/`job_id` on every pipeline line.

---

## 12. Non-Goals & Future Work

Deliberate cuts, each with its documented upgrade path:

1. **Multi-tenancy / auth** — single user, one tree. Extension point: `users/{id}/...` prefix in the object store + user scoping in the schema.
2. **Chunked ingestion** — designed but deferred: `POST /transcripts` (open shell) → `POST /:id/messages` (batch append, idempotent on `(transcript_id, seq)`) → `POST /:id/finalize` (validates seq gaps, enqueues). Single-shot POST becomes sugar over create+append+finalize. LLM processing stays per finalized transcript (facts span chunk boundaries; per-chunk memory writes multiply concurrency problems), with internal map-reduce summarization only when a transcript exceeds context.
3. **Huge transcripts / streaming** — current caps: 256 KB body, 100 KB per message. Upgrade: chunked ingestion above, or presigned upload to object storage with the API registering a pointer; retrieval already covered by paginated messages. The real bottleneck at that size is LLM context, handled by chunked summarization.
4. **Grep at scale** — scan works for hundreds of files; beyond that, index file contents on write into Postgres full-text or SQLite FTS5 behind the same endpoint.
5. **Queue at scale** — Postgres-as-queue holds to thousands of jobs/sec; the swap to Kafka/SQS happens behind the existing queue interface. Splitting API/worker into gRPC microservices is an org-driven decision, not a load-driven one — the deployment seam (separate entrypoints, shared DB/object store) already exists.
6. **MCP server** — expose `memory_ls`, `memory_cat`, `memory_grep` as MCP tools (official Go SDK; stdio transport), making this a memory backend any agent can mount — the same loop as Anthropic's memory tool. Read-only first: agent-initiated writes should go through transcript ingestion, not bypass the extraction/merge pipeline and its invariants. Demoable inside Claude Desktop.
7. **Memory hygiene over time** — size-triggered splits of long files (subdirectory + index stub); promotion of ever-growing `knowledge/` topic files into `projects/` (move + provenance note); a code-only **lint** pass over the tree — dangling cross-references, orphan files, naming violations, provenance integrity — reusing the write-path validators (Karpathy's answer to wiki decay through neglect); eventual pruning/archiving of stale facts; ledger offload to a `file_transcripts` table.
8. **Full rebuild** — transcripts are the immutable system of record, so the entire tree can be regenerated under a new schema or prompt version by replaying transcripts in `occurred_at` order; an admin `rebuild` command is the natural home.
9. **Considered and rejected:** Parquet + DuckDB as the memory layer — the access pattern is small, mutable, human- and LLM-readable text files navigated via ls/cat/grep, not columnar scans. DuckDB remains a candidate for an analytics sidecar only.
