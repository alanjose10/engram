// Package httpapi is engram's HTTP layer. It uses the standard library
// net/http.ServeMux (Go 1.22+ method + wildcard routing covers the
// /memories/{path...} needs from PRD §5) rather than a third-party router.
package httpapi

import (
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"engram/internal/objectstore"
	"engram/internal/transcripts"
)

type Server struct {
	logger      *slog.Logger
	pool        *pgxpool.Pool
	transcripts *transcripts.Store
	tree        *objectstore.Tree
}

// NewServer wires the HTTP routes. Its collaborators are injected rather
// than constructed here so the API and the worker share one instance of
// each — building them in both places meant two constructions to keep in
// sync for no benefit.
func NewServer(logger *slog.Logger, pool *pgxpool.Pool, store *transcripts.Store, tree *objectstore.Tree) *http.Server {
	s := &Server{
		logger:      logger,
		pool:        pool,
		transcripts: store,
		tree:        tree,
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

	return &http.Server{Handler: requestLogger(logger, mux)}
}
