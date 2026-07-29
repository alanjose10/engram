// Package objectstore wraps the MinIO client and owns the small set of
// bucket-lifecycle operations engram needs at startup (PRD §11): ensuring
// the bucket exists and that the static, code-owned _schema.md is present.
package objectstore

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

//go:embed schema.md
var schemaDoc []byte

// SchemaObjectName is the code-owned tree-schema doc. It is a reserved
// name the router must never target for writes, but it is deliberately
// readable — listable, cat-able and greppable — so the tree stays
// self-describing to anything that mounts it (PRD §7).
const SchemaObjectName = "_schema.md"

type Config struct {
	Endpoint  string
	AccessKey string
	SecretKey string
	UseSSL    bool
}

func Connect(cfg Config) (*minio.Client, error) {
	client, err := minio.New(cfg.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: cfg.UseSSL,
	})
	if err != nil {
		return nil, fmt.Errorf("create minio client: %w", err)
	}
	return client, nil
}

// EnsureBucket creates bucket if it doesn't exist. api and worker boot
// concurrently in docker-compose and both call this, so the BucketExists
// check above is only an optimization, not a race guard: if both see
// "doesn't exist" and both call MakeBucket, the loser gets a
// BucketAlreadyOwnedByYou error, which is tolerated here as success —
// the same pattern used for the migration advisory lock and the
// idempotency-key unique-violation race.
func EnsureBucket(ctx context.Context, client *minio.Client, bucket string) error {
	exists, err := client.BucketExists(ctx, bucket)
	if err != nil {
		return fmt.Errorf("check bucket %s: %w", bucket, err)
	}
	if exists {
		return nil
	}
	if err := client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
		code := minio.ToErrorResponse(err).Code
		if code == "BucketAlreadyOwnedByYou" || code == "BucketAlreadyExists" {
			return nil
		}
		return fmt.Errorf("create bucket %s: %w", bucket, err)
	}
	return nil
}

// WriteSchemaDoc (re)writes the static tree schema document. It overwrites
// unconditionally on every startup — the content is fully static and
// deterministic, so this is cheap and keeps an upgraded binary's schema
// doc from ever going stale against an existing bucket.
func WriteSchemaDoc(ctx context.Context, client *minio.Client, bucket string) error {
	_, err := client.PutObject(ctx, bucket, SchemaObjectName,
		bytes.NewReader(schemaDoc), int64(len(schemaDoc)),
		minio.PutObjectOptions{ContentType: "text/markdown"},
	)
	if err != nil {
		return fmt.Errorf("write %s: %w", SchemaObjectName, err)
	}
	return nil
}
