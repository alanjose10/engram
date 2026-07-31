//go:build integration

// Package integration holds the testcontainers-backed suite (PRD §10):
// components wired to real Postgres and MinIO, exercising the behaviors
// that unit tests can't reach — transactions, SKIP LOCKED, object-store
// round-trips, crash replay.
//
// Run with: go test -tags integration ./internal/integration/ (needs Docker).
package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	miniogo "github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/stretchr/testify/require"
	tcminio "github.com/testcontainers/testcontainers-go/modules/minio"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"engram/internal/db"
	"engram/internal/objectstore"
)

// testUserID is the user_id seeded by every suite in this package unless a
// test specifically needs more than one (e.g. user_parallelism_test.go).
const testUserID = "u1"

// startPostgres launches a disposable Postgres, connects a pool, and runs
// the real migrations — the same code path production boots through.
func startPostgres(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()

	container, err := tcpostgres.Run(ctx, "postgres:16-alpine",
		tcpostgres.WithDatabase("engram"),
		tcpostgres.WithUsername("engram"),
		tcpostgres.WithPassword("engram"),
		tcpostgres.BasicWaitStrategies(),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = container.Terminate(context.Background()) })

	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)

	pool, err := db.Connect(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	require.NoError(t, db.Migrate(ctx, pool))
	return pool
}

// startMinio launches a disposable MinIO and returns a Tree over a fresh
// bucket.
func startMinio(t *testing.T) *objectstore.Tree {
	t.Helper()
	ctx := context.Background()

	container, err := tcminio.Run(ctx, "minio/minio:latest")
	require.NoError(t, err)
	t.Cleanup(func() { _ = container.Terminate(context.Background()) })

	endpoint, err := container.ConnectionString(ctx)
	require.NoError(t, err)

	client, err := miniogo.New(endpoint, &miniogo.Options{
		Creds: credentials.NewStaticV4(container.Username, container.Password, ""),
	})
	require.NoError(t, err)

	bucket := fmt.Sprintf("engram-test-%d", time.Now().UnixNano())
	require.NoError(t, objectstore.EnsureBucket(ctx, client, bucket))

	return objectstore.NewTree(client, bucket)
}

// decodeJSON is a small helper so tests can assert on parsed responses
// rather than raw bytes.
func decodeJSON(r io.Reader, v any) error {
	return json.NewDecoder(r).Decode(v)
}
