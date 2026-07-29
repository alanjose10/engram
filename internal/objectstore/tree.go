package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/minio/minio-go/v7"
)

// ErrNotFound is returned by Tree.Get when the object does not exist —
// the normal "this memory file doesn't exist yet" case, which the apply
// stage handles by rendering a fresh file (PRD §8 step 5).
var ErrNotFound = errors.New("objectstore: object not found")

// Tree is the read/write surface over the memory tree in object storage.
type Tree struct {
	client *minio.Client
	bucket string
}

func NewTree(client *minio.Client, bucket string) *Tree {
	return &Tree{client: client, bucket: bucket}
}

// List returns every memory file path in the tree, excluding the
// code-owned schema doc — the router must never target it, and including
// it in the listing handed to the LLM would invite exactly that (PRD §7).
func (t *Tree) List(ctx context.Context) ([]string, error) {
	var paths []string
	for obj := range t.client.ListObjects(ctx, t.bucket, minio.ListObjectsOptions{Recursive: true}) {
		if obj.Err != nil {
			return nil, fmt.Errorf("list tree: %w", obj.Err)
		}
		if obj.Key == schemaObjectName || !strings.HasSuffix(obj.Key, ".md") {
			continue
		}
		paths = append(paths, obj.Key)
	}
	return paths, nil
}

func (t *Tree) Get(ctx context.Context, path string) ([]byte, error) {
	obj, err := t.client.GetObject(ctx, t.bucket, path, minio.GetObjectOptions{})
	if err != nil {
		return nil, fmt.Errorf("get %s: %w", path, err)
	}
	defer obj.Close()

	data, err := io.ReadAll(obj)
	if err != nil {
		// MinIO surfaces a missing object lazily, on read rather than on
		// GetObject, so the not-found check belongs here.
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return data, nil
}

func (t *Tree) Put(ctx context.Context, path string, data []byte) error {
	_, err := t.client.PutObject(ctx, t.bucket, path,
		strings.NewReader(string(data)), int64(len(data)),
		minio.PutObjectOptions{ContentType: "text/markdown"},
	)
	if err != nil {
		return fmt.Errorf("put %s: %w", path, err)
	}
	return nil
}
