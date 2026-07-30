# engram

A service that ingests conversation transcripts, extracts durable memories
with an LLM, stores them as a navigable file tree in object storage, and
exposes unix-style read operations (`ls`, `cat`, `grep`) over REST.

See `docs/memory-wiki-prd.md` for the full design, and `TASKS.md` for
build progress.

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

## Configuration

All configuration is via environment variables (see `.env.example` and
`internal/config/config.go`):

| Variable | Required | Default | Purpose |
|---|---|---|---|
| `DATABASE_URL` | yes | — | Postgres connection string |
| `S3_ENDPOINT` | yes | — | MinIO/S3 endpoint, e.g. `localhost:9000` |
| `S3_ACCESS_KEY` | yes | — | MinIO/S3 access key |
| `S3_SECRET_KEY` | yes | — | MinIO/S3 secret key |
| `S3_BUCKET` | no | `engram-memories` | Bucket the memory tree lives in |
| `S3_USE_SSL` | no | `false` | Set `true` for TLS-terminated S3 endpoints |
| `HTTP_ADDR` | no | `:8080` | API server listen address |
| `LOG_LEVEL` | no | `info` | `debug` \| `info` \| `warn` \| `error` |

## Running tests

Four layers, separated by build tag so the default run stays fast and needs nothing but Go.

```
go test ./...                                  # 1. unit — no Docker, no network, no API key
go test -tags integration ./internal/integration/   # 2. integration — needs Docker
go test -tags e2e ./internal/e2e/                   # 3. end-to-end — needs a running stack
LLM_API_KEY=sk-... go test -tags eval ./internal/llm/  # 4. prompt evals — real model, costs money
```

| Layer | Scope | Requires |
|---|---|---|
| **Unit** | Pure logic: path/slug validation, front-matter round-trip, provenance parse/strip, routing, request validation, idempotency hashing, the no-loss merge invariant, grep matchers | nothing |
| **Integration** | Components against real Postgres + MinIO via testcontainers: ingest transaction atomicity, idempotency semantics (incl. an 8-way concurrent same-key race), `SKIP LOCKED` claiming under concurrent workers, stale-lock reaping, backoff scheduling, and a **crash-replay** test that faults the object store mid-job and asserts the retry writes exactly the missing file | Docker |
| **E2E** | The stack as a black box over HTTP — ingest → poll → read back via ls/cat/grep, raw-text path, idempotency, error envelopes | `docker compose up -d` |
| **Evals** | Prompt quality against a real model: 3 extraction fixtures (rich conversation, all-chitchat, adversarial suggestions/speculation) + 3 merge fixtures (APPEND, UPDATE-with-contradiction, SKIP-duplicate). Fuzzy match on fact content, exact on category/slug | `LLM_API_KEY` |

E2E against a non-default port:

```
API_PORT=18080 docker compose up -d --build
ENGRAM_BASE_URL=http://localhost:18080 go test -tags e2e ./internal/e2e/
```

The evals are deliberately excluded from CI-on-every-commit: they cost money and are non-deterministic. A failure there means the *prompt* regressed — read the logged facts before changing code.

## Development

```
go build ./...     # compile
go vet ./...        # static checks
gofmt -l .           # formatting (should print nothing)
```
