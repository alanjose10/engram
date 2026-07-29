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
	"syscall"
	"time"

	"engram/internal/config"
	"engram/internal/db"
	"engram/internal/httpapi"
	"engram/internal/llm"
	"engram/internal/logging"
	"engram/internal/objectstore"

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

	pool, store, err := bootstrap(ctx, cfg, logger)
	if err != nil {
		logger.Error("bootstrap failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	switch os.Args[1] {
	case "api":
		runAPI(ctx, cfg, logger, pool, store)
	case "worker":
		runWorker(ctx, logger)
	case "all":
		go runWorker(ctx, logger)
		runAPI(ctx, cfg, logger, pool, store)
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
func bootstrap(ctx context.Context, cfg config.Config, logger *slog.Logger) (*pgxpool.Pool, *minio.Client, error) {
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, nil, fmt.Errorf("connect database: %w", err)
	}
	// Every error path below must close pool before returning -- once
	// db.Connect succeeds it holds live connections that nothing else will
	// release for us.
	if err := db.Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, nil, fmt.Errorf("run migrations: %w", err)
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
		return nil, nil, fmt.Errorf("connect object store: %w", err)
	}
	if err := objectstore.EnsureBucket(ctx, store, cfg.S3Bucket); err != nil {
		pool.Close()
		return nil, nil, fmt.Errorf("ensure bucket: %w", err)
	}
	if err := objectstore.WriteSchemaDoc(ctx, store, cfg.S3Bucket); err != nil {
		pool.Close()
		return nil, nil, fmt.Errorf("write schema doc: %w", err)
	}
	logger.Info("object store ready", "bucket", cfg.S3Bucket)

	// Construct the LLM provider during bootstrap so a bad LLM_PROVIDER or
	// a missing key fails at startup rather than on the first job (M5 will
	// take this as a dependency; nothing consumes it yet).
	if _, err := llm.New(llm.Config{
		Provider: cfg.LLMProvider,
		APIKey:   cfg.LLMAPIKey,
		Model:    cfg.LLMModel,
	}); err != nil {
		pool.Close()
		return nil, nil, fmt.Errorf("configure llm provider: %w", err)
	}
	logger.Info("llm provider ready", "provider", cfg.LLMProvider, "model", cfg.LLMModel)

	return pool, store, nil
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

// runWorker will grow into the job-processing loop in M5 (PRD §8). For now
// it just participates in the shared bootstrap and lifecycle so `worker`
// and `all` behave sensibly in docker-compose ahead of that milestone.
func runWorker(ctx context.Context, logger *slog.Logger) {
	logger.Info("worker ready (job processing not yet implemented)")
	<-ctx.Done()
	logger.Info("worker shutting down")
}
