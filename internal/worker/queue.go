// Package worker implements the background pipeline: claim → extract →
// route → apply → complete (PRD §8). Durability comes from Postgres
// checkpoints rather than in-memory hand-offs, so a crash anywhere resumes
// with exactly the missing work.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// staleLockTimeout is how long a 'processing' job may sit untouched before
// another worker reclaims it — the dead-worker reaper (PRD §8 step 1).
const staleLockTimeout = 10 * time.Minute

// ErrNoJobs signals an empty claim, i.e. nothing is due right now.
var ErrNoJobs = errors.New("worker: no claimable jobs")

// Job is a claimed unit of work.
type Job struct {
	ID           int64
	UserID       string
	TranscriptID string
	Attempts     int
	MaxAttempts  int

	// ExtractionResult is the phase-1 checkpoint. Non-nil means extraction
	// already ran and must not run again — retries replay the frozen plan
	// rather than re-extracting, which keeps routing stable and makes
	// retries token-free past this point (PRD §8 step 3).
	ExtractionResult []byte
}

// defaultBackoffBase mirrors backoff's previous hardcoded 1-minute unit,
// used when a Queue's BackoffBase is left unset.
const defaultBackoffBase = time.Minute

type Queue struct {
	pool *pgxpool.Pool

	// BackoffBase is the unit Reschedule's exponential backoff multiplies
	// (PRD §11's "retry/backoff settings" config knob,
	// WORKER_BACKOFF_BASE: 2x, 4x, 8x, ...). Exported and mutable rather
	// than a constructor parameter so existing NewQueue(pool) call sites
	// keep compiling unchanged; callers that want a non-default value set
	// it right after construction.
	BackoffBase time.Duration
}

func NewQueue(pool *pgxpool.Pool) *Queue {
	return &Queue{pool: pool, BackoffBase: defaultBackoffBase}
}

// Claim atomically takes the next due job. SKIP LOCKED handles live
// contention between workers; locked_at reaps jobs abandoned by a dead
// worker; next_run_at keeps backed-off jobs out of the claim set.
//
// attempts is incremented here, at claim time, rather than on failure as
// PRD §8 describes. Same end state for a normal transient failure, but it
// also bounds a crash loop: a worker that dies mid-job would otherwise be
// reclaimed by the stale-lock reaper forever without the counter ever
// advancing.
func (q *Queue) Claim(ctx context.Context) (Job, error) {
	var j Job
	err := q.pool.QueryRow(ctx, `
		UPDATE jobs SET status = 'processing', locked_at = now(), attempts = attempts + 1, updated_at = now()
		FROM transcripts t
		WHERE jobs.transcript_id = t.id
		  AND jobs.id = (
			SELECT id FROM jobs
			WHERE (status = 'pending' AND next_run_at <= now())
			   OR (status = 'processing' AND locked_at < now() - $1::interval)
			ORDER BY next_run_at
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)
		RETURNING jobs.id, t.user_id, jobs.transcript_id, jobs.attempts, jobs.max_attempts, jobs.extraction_result
	`, staleLockTimeout.String()).Scan(&j.ID, &j.UserID, &j.TranscriptID, &j.Attempts, &j.MaxAttempts, &j.ExtractionResult)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, ErrNoJobs
	}
	if err != nil {
		return Job{}, fmt.Errorf("claim job: %w", err)
	}
	return j, nil
}

// userLockNamespace is a distinct advisory-lock keyspace from
// db.migrationLockKey (8237410) — belt-and-braces documentation of
// separation; Postgres's two-key form never collides with the
// single-key bigint form regardless, by the engine's own guarantee.
const userLockNamespace = 741852963

// TryLockUser attempts a non-blocking, session-scoped advisory lock for
// one user_id. Non-blocking is essential: a blocking wait would stall
// this process's one goroutine on a lock that might clear in
// milliseconds, when it could instead go claim a different (unlocked)
// user's job immediately. Acquires a dedicated connection (session
// advisory locks are tied to the connection that took them, mirroring
// db.Migrate's pattern) — on success, the caller must call the returned
// unlock exactly once (e.g. via defer) once done; unlock also releases
// the connection. On failure to acquire, the connection is released
// immediately and unlock is nil.
func (q *Queue) TryLockUser(ctx context.Context, userID string) (acquired bool, unlock func(), err error) {
	conn, err := q.pool.Acquire(ctx)
	if err != nil {
		return false, nil, fmt.Errorf("acquire connection for user lock: %w", err)
	}

	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1, hashtext($2))`, userLockNamespace, userID).Scan(&acquired); err != nil {
		conn.Release()
		return false, nil, fmt.Errorf("try user lock: %w", err)
	}
	if !acquired {
		conn.Release()
		return false, nil, nil
	}

	return true, func() {
		conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1, hashtext($2))`, userLockNamespace, userID)
		conn.Release()
	}, nil
}

// Requeue releases a job back to pending immediately, no backoff (unlike
// Reschedule), and undoes Claim's attempts++ (floored at 0) — losing a
// per-user lock race is contention between healthy workers, not a
// processing failure, and must not burn the retry budget.
func (q *Queue) Requeue(ctx context.Context, jobID int64) error {
	if _, err := q.pool.Exec(ctx, `
		UPDATE jobs SET status = 'pending', next_run_at = now(), locked_at = NULL,
		                attempts = GREATEST(attempts - 1, 0), updated_at = now()
		WHERE id = $1
	`, jobID); err != nil {
		return fmt.Errorf("requeue job: %w", err)
	}
	return nil
}

// Checkpoint freezes the extraction result so retries replay it instead of
// re-extracting (PRD §8 step 3).
func (q *Queue) Checkpoint(ctx context.Context, jobID int64, result []byte) error {
	_, err := q.pool.Exec(ctx,
		`UPDATE jobs SET extraction_result = $2::jsonb, updated_at = now() WHERE id = $1`,
		jobID, result)
	if err != nil {
		return fmt.Errorf("checkpoint extraction: %w", err)
	}
	return nil
}

// Complete marks a job done. A non-empty warnings list moves it to
// completed_with_warnings — degraded but lossless (PRD §8).
func (q *Queue) Complete(ctx context.Context, jobID int64, filesWritten []string, warnings any) error {
	status := "completed"
	warningsJSON, err := marshalOrNull(warnings)
	if err != nil {
		return err
	}
	if warningsJSON != nil {
		status = "completed_with_warnings"
	}

	files, err := json.Marshal(filesWritten)
	if err != nil {
		return fmt.Errorf("marshal files_written: %w", err)
	}

	if _, err := q.pool.Exec(ctx, `
		UPDATE jobs SET status = $2, files_written = $3::jsonb, warnings = $4::jsonb,
		                last_error = NULL, locked_at = NULL, updated_at = now()
		WHERE id = $1
	`, jobID, status, files, warningsJSON); err != nil {
		return fmt.Errorf("complete job: %w", err)
	}
	return nil
}

// Reschedule returns a job to pending with an exponential backoff, or
// gives up and marks it failed once attempts are exhausted. Backoff is
// scheduled via next_run_at rather than slept in-process, so the goroutine
// is freed and the stale-lock reaper never fires on a healthy backoff
// (PRD §8 failure policy).
func (q *Queue) Reschedule(ctx context.Context, j Job, cause error) error {
	if j.Attempts >= j.MaxAttempts {
		if _, err := q.pool.Exec(ctx, `
			UPDATE jobs SET status = 'failed', last_error = $2, locked_at = NULL, updated_at = now()
			WHERE id = $1
		`, j.ID, cause.Error()); err != nil {
			return fmt.Errorf("mark job failed: %w", err)
		}
		return nil
	}

	if _, err := q.pool.Exec(ctx, `
		UPDATE jobs SET status = 'pending', next_run_at = now() + $2::interval,
		                last_error = $3, locked_at = NULL, updated_at = now()
		WHERE id = $1
	`, j.ID, q.backoff(j.Attempts).String(), cause.Error()); err != nil {
		return fmt.Errorf("reschedule job: %w", err)
	}
	return nil
}

// backoff grows exponentially with the attempt count: 2x, 4x, 8x
// BackoffBase (2m, 4m, 8m, ... at the default 1-minute base).
func (q *Queue) backoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	return time.Duration(1<<uint(attempts)) * q.BackoffBase
}

// marshalOrNull returns nil (SQL NULL) for an empty value, so an
// untroubled job leaves warnings NULL rather than storing "[]".
func marshalOrNull(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	encoded, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("marshal warnings: %w", err)
	}
	switch string(encoded) {
	case "null", "[]", "{}":
		return nil, nil
	}
	return encoded, nil
}
