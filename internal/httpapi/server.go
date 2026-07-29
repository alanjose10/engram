// Package httpapi is engram's HTTP layer. It uses the standard library
// net/http.ServeMux (Go 1.22+ method + wildcard routing covers the
// /memories/{path...} needs from PRD §5) rather than a third-party router.
package httpapi

import (
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"

	"engram/internal/objectstore"
	"engram/internal/transcripts"
)

type Server struct {
	logger      *slog.Logger
	pool        *pgxpool.Pool
	store       *minio.Client
	bucket      string
	transcripts *transcripts.Store
	tree        *objectstore.Tree
}

func NewServer(logger *slog.Logger, pool *pgxpool.Pool, store *minio.Client, bucket string) *http.Server {
	s := &Server{
		logger:      logger,
		pool:        pool,
		store:       store,
		bucket:      bucket,
		transcripts: transcripts.NewStore(pool),
		tree:        objectstore.NewTree(store, bucket),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("POST /transcripts", s.handleCreateTranscript)
	mux.HandleFunc("GET /transcripts/{id}", s.handleGetTranscript)
	mux.HandleFunc("GET /transcripts/{id}/messages", s.handleListMessages)
	mux.HandleFunc("POST /transcripts/{id}/retry", s.handleRetryTranscript)

	// "grep" is a reserved top-level name (PRD §5) — the path validator
	// keeps the router from ever creating a memory file that would collide
	// with it, and ServeMux prefers this more specific pattern over the
	// wildcard below.
	mux.HandleFunc("GET /memories/grep", s.handleGrep)
	mux.HandleFunc("GET /memories/{path...}", s.handleMemories)

	return &http.Server{Handler: mux}
}
