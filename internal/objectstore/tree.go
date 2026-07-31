package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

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

// List returns every memory file path under prefix, including the
// code-owned schema doc when prefix is empty — it is deliberately
// readable and greppable (PRD §7). Callers that must not offer it as a
// *write* target (the worker, building the listing it hands to the LLM)
// filter it themselves.
func (t *Tree) List(ctx context.Context, prefix string) ([]string, error) {
	var paths []string
	for obj := range t.client.ListObjects(ctx, t.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if obj.Err != nil {
			return nil, fmt.Errorf("list tree: %w", obj.Err)
		}
		if !strings.HasSuffix(obj.Key, ".md") {
			continue
		}
		paths = append(paths, obj.Key)
	}
	return paths, nil
}

// Ping reports whether the tree's bucket is reachable. It exists so
// callers that only read and write memory files (the HTTP layer) never
// need to hold a raw MinIO client just to health-check it.
func (t *Tree) Ping(ctx context.Context) error {
	if _, err := t.client.BucketExists(ctx, t.bucket); err != nil {
		return fmt.Errorf("reach bucket %s: %w", t.bucket, err)
	}
	return nil
}

// Entry is one item in a directory listing.
type Entry struct {
	Name      string
	IsDir     bool
	Size      int64
	UpdatedAt time.Time
}

// ListDir lists one level under prefix (or the whole subtree when
// recursive). Object stores have no real directories — a "directory" is a
// common prefix, which is why an empty one cannot exist and simply reads
// as a 404 (PRD §5).
func (t *Tree) ListDir(ctx context.Context, prefix string, recursive bool) ([]Entry, error) {
	var entries []Entry
	for obj := range t.client.ListObjects(ctx, t.bucket, minio.ListObjectsOptions{
		Prefix:    prefix,
		Recursive: recursive,
	}) {
		if obj.Err != nil {
			return nil, fmt.Errorf("list %q: %w", prefix, obj.Err)
		}
		name := strings.TrimPrefix(obj.Key, prefix)
		if name == "" {
			continue
		}
		if isDir := strings.HasSuffix(obj.Key, "/"); isDir {
			entries = append(entries, Entry{Name: strings.TrimSuffix(name, "/"), IsDir: true})
			continue
		}
		entries = append(entries, Entry{
			Name:      name,
			Size:      obj.Size,
			UpdatedAt: obj.LastModified,
		})
	}
	return entries, nil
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
