// Command app is engram's single binary. Subcommands share one codebase
// and one bootstrap path (PRD §2): api, worker, all.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"engram/internal/config"
	"engram/internal/db"
	"engram/internal/httpapi"
	"engram/internal/llm"
	"engram/internal/logging"
	"engram/internal/objectstore"
	"engram/internal/transcripts"
	"engram/internal/worker"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config error:", err)
		os.Exit(1)
	}
	logger := logging.New(cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, store, provider, err := bootstrap(ctx, cfg, logger)
	if err != nil {
		logger.Error("bootstrap failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	switch os.Args[1] {
	case "api":
		runAPI(ctx, cfg, logger, pool, store)
	case "worker":
		runWorker(ctx, logger, pool, store, provider, cfg.S3Bucket)
	case "all":
		// Wait for the worker to drain before returning, so main's
		// deferred pool.Close() can't pull the pool out from under a job
		// that is still mid-flight (the same shutdown-ordering trap the
		// API server had).
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			runWorker(ctx, logger, pool, store, provider, cfg.S3Bucket)
		}()
		runAPI(ctx, cfg, logger, pool, store)
		wg.Wait()
	default:
		usage()
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: app [api|worker|all]")
}

// bootstrap performs the startup sequence shared by every subcommand:
// connect + migrate Postgres, connect MinIO + ensure bucket + write the
// static schema doc (PRD §11).
func bootstrap(ctx context.Context, cfg config.Config, logger *slog.Logger) (*pgxpool.Pool, *minio.Client, llm.Provider, error) {
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("connect database: %w", err)
	}
	// Every error path below must close pool before returning -- once
	// db.Connect succeeds it holds live connections that nothing else will
	// release for us.
	if err := db.Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, nil, nil, fmt.Errorf("run migrations: %w", err)
	}
	logger.Info("database ready")

	store, err := objectstore.Connect(objectstore.Config{
		Endpoint:  cfg.S3Endpoint,
		AccessKey: cfg.S3AccessKey,
		SecretKey: cfg.S3SecretKey,
		UseSSL:    cfg.S3UseSSL,
	})
	if err != nil {
		pool.Close()
		return nil, nil, nil, fmt.Errorf("connect object store: %w", err)
	}
	if err := objectstore.EnsureBucket(ctx, store, cfg.S3Bucket); err != nil {
		pool.Close()
		return nil, nil, nil, fmt.Errorf("ensure bucket: %w", err)
	}
	if err := objectstore.WriteSchemaDoc(ctx, store, cfg.S3Bucket); err != nil {
		pool.Close()
		return nil, nil, nil, fmt.Errorf("write schema doc: %w", err)
	}
	logger.Info("object store ready", "bucket", cfg.S3Bucket)

	// Construct the LLM provider during bootstrap so a bad LLM_PROVIDER or
	// a missing key fails at startup rather than on the first job.
	provider, err := llm.New(llm.Config{
		Provider: cfg.LLMProvider,
		APIKey:   cfg.LLMAPIKey,
		Model:    cfg.LLMModel,
	})
	if err != nil {
		pool.Close()
		return nil, nil, nil, fmt.Errorf("configure llm provider: %w", err)
	}
	logger.Info("llm provider ready", "provider", cfg.LLMProvider, "model", cfg.LLMModel)

	return pool, store, provider, nil
}

func runAPI(ctx context.Context, cfg config.Config, logger *slog.Logger, pool *pgxpool.Pool, store *minio.Client) {
	srv := httpapi.NewServer(logger, pool, store, cfg.S3Bucket)
	srv.Addr = cfg.HTTPAddr

	// ListenAndServe returns ErrServerClosed as soon as Shutdown closes the
	// listeners -- well before Shutdown itself finishes draining in-flight
	// connections (per net/http's own doc: "make sure the program doesn't
	// exit and waits instead for Shutdown to return"). shutdownDone lets
	// the caller (main, via its deferred pool.Close()) block until the
	// drain actually completes, instead of racing it.
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("api server shutdown", "error", err)
		}
	}()

	logger.Info("api server starting", "addr", cfg.HTTPAddr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("api server error", "error", err)
		os.Exit(1)
	}

	<-shutdownDone
}

// runWorker runs the background job pipeline (PRD §8) until ctx is
// cancelled, draining any in-flight job first.
func runWorker(ctx context.Context, logger *slog.Logger, pool *pgxpool.Pool, store *minio.Client, provider llm.Provider, bucket string) {
	w := worker.New(
		worker.NewQueue(pool),
		transcripts.NewStore(pool),
		objectstore.NewTree(store, bucket),
		provider,
		logger,
	)
	if err := w.Run(ctx); err != nil {
		logger.Error("worker error", "error", err)
	}
	logger.Info("worker stopped")
}
