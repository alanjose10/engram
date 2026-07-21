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

```
go test ./...          # run all tests
go test ./... -v       # verbose, per-test output
go test ./internal/transcripts/...   # a single package
```

All current tests are unit tests — pure functions with no DB/MinIO required (request validation, idempotency hashing, pagination parsing), living alongside the code they test as `*_test.go`. Integration tests (testcontainers-backed, against real Postgres/MinIO) and end-to-end tests are tracked as M7 in `TASKS.md` and don't exist yet.

## Development

```
go build ./...     # compile
go vet ./...        # static checks
gofmt -l .           # formatting (should print nothing)
```
