// Package httpapi is engram's HTTP layer. It uses the standard library
// net/http.ServeMux (Go 1.22+ method + wildcard routing covers the
// /memories/{path...} needs from PRD §5) rather than a third-party router.
package httpapi

import (
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"

	"engram/internal/transcripts"
)

type Server struct {
	logger      *slog.Logger
	pool        *pgxpool.Pool
	store       *minio.Client
	bucket      string
	transcripts *transcripts.Store
}

func NewServer(logger *slog.Logger, pool *pgxpool.Pool, store *minio.Client, bucket string) *http.Server {
	s := &Server{logger: logger, pool: pool, store: store, bucket: bucket, transcripts: transcripts.NewStore(pool)}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("POST /transcripts", s.handleCreateTranscript)
	mux.HandleFunc("GET /transcripts/{id}", s.handleGetTranscript)
	mux.HandleFunc("GET /transcripts/{id}/messages", s.handleListMessages)
	mux.HandleFunc("POST /transcripts/{id}/retry", s.handleRetryTranscript)

	return &http.Server{Handler: mux}
}
