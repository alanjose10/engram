//go:build integration

package integration

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/suite"

	"engram/internal/transcripts"
	"engram/internal/worker"
)

type QueueSuite struct {
	suite.Suite
	pool  *pgxpool.Pool
	store *transcripts.Store
	queue *worker.Queue
}

func TestQueueSuite(t *testing.T) {
	suite.Run(t, new(QueueSuite))
}

func (s *QueueSuite) SetupSuite() {
	s.pool = startPostgres(s.T())
	s.store = transcripts.NewStore(s.pool)
	s.queue = worker.NewQueue(s.pool)
}

// SetupTest truncates between tests so claim ordering is deterministic —
// a leaked pending job from an earlier test would otherwise be claimed
// first and make assertions non-reproducible.
func (s *QueueSuite) SetupTest() {
	_, err := s.pool.Exec(context.Background(),
		`TRUNCATE jobs, messages, transcripts RESTART IDENTITY CASCADE`)
	s.Require().NoError(err)
}

func (s *QueueSuite) seedTranscript(hash string) string {
	result, err := s.store.Create(context.Background(), transcripts.CreateInput{
		UserID:      testUserID,
		OccurredAt:  time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		Messages:    []transcripts.Message{{Seq: 1, Role: "user", Content: "hello"}},
		Metadata:    []byte(`{}`),
		PayloadHash: hash,
	})
	s.Require().NoError(err)
	return result.Transcript.ID
}

func (s *QueueSuite) TestClaimReturnsErrNoJobsWhenEmpty() {
	_, err := s.queue.Claim(context.Background())
	s.ErrorIs(err, worker.ErrNoJobs)
}

func (s *QueueSuite) TestClaimIncrementsAttemptsAndLocks() {
	ctx := context.Background()
	id := s.seedTranscript("claim-1")

	job, err := s.queue.Claim(ctx)
	s.Require().NoError(err)
	s.Equal(id, job.TranscriptID)
	s.Equal(1, job.Attempts, "attempts increments at claim time to bound crash loops")

	var status string
	var lockedAt *time.Time
	s.Require().NoError(s.pool.QueryRow(ctx,
		`SELECT status, locked_at FROM jobs WHERE id=$1`, job.ID).Scan(&status, &lockedAt))
	s.Equal("processing", status)
	s.NotNil(lockedAt)
}

// The core concurrency guarantee: N workers racing for one job means one
// winner and no duplicates. This is what SKIP LOCKED buys.
func (s *QueueSuite) TestSkipLockedGivesEachJobToExactlyOneWorker() {
	ctx := context.Background()
	const jobs = 5
	for i := range jobs {
		s.seedTranscript("skiplocked-" + string(rune('a'+i)))
	}

	const workers = 8
	var mu sync.Mutex
	claimed := map[int64]int{}

	var wg sync.WaitGroup
	start := make(chan struct{})
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for {
				job, err := s.queue.Claim(ctx)
				if errors.Is(err, worker.ErrNoJobs) {
					return
				}
				if err != nil {
					return
				}
				mu.Lock()
				claimed[job.ID]++
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()

	s.Len(claimed, jobs, "every job should be claimed exactly once")
	for id, count := range claimed {
		s.Equal(1, count, "job %d was claimed more than once", id)
	}
}

// A worker that dies mid-job leaves the row in 'processing' forever; the
// stale-lock reaper is what returns it to circulation.
func (s *QueueSuite) TestStaleLockIsReclaimed() {
	ctx := context.Background()
	s.seedTranscript("stale-1")

	first, err := s.queue.Claim(ctx)
	s.Require().NoError(err)

	// Still locked and fresh: nobody else may take it.
	_, err = s.queue.Claim(ctx)
	s.ErrorIs(err, worker.ErrNoJobs)

	// Simulate the owning worker dying 11 minutes ago.
	_, err = s.pool.Exec(ctx,
		`UPDATE jobs SET locked_at = now() - interval '11 minutes' WHERE id=$1`, first.ID)
	s.Require().NoError(err)

	reclaimed, err := s.queue.Claim(ctx)
	s.Require().NoError(err)
	s.Equal(first.ID, reclaimed.ID)
	s.Equal(2, reclaimed.Attempts, "reclaiming a dead worker's job still advances attempts")
}

// Backoff must be scheduled via next_run_at, not slept in-process, so the
// job stays out of the claim set without holding a goroutine.
func (s *QueueSuite) TestRescheduleBacksOffAndGatesClaiming() {
	ctx := context.Background()
	s.seedTranscript("backoff-1")

	job, err := s.queue.Claim(ctx)
	s.Require().NoError(err)
	s.Require().NoError(s.queue.Reschedule(ctx, job, errors.New("transient boom")))

	var status string
	var future bool
	var lastError *string
	s.Require().NoError(s.pool.QueryRow(ctx,
		`SELECT status, next_run_at > now(), last_error FROM jobs WHERE id=$1`, job.ID,
	).Scan(&status, &future, &lastError))
	s.Equal("pending", status)
	s.True(future, "next_run_at must be in the future")
	s.Require().NotNil(lastError)
	s.Contains(*lastError, "transient boom")

	// Backed off, so not claimable yet.
	_, err = s.queue.Claim(ctx)
	s.ErrorIs(err, worker.ErrNoJobs)

	// Once due, it returns to the claim set.
	_, err = s.pool.Exec(ctx, `UPDATE jobs SET next_run_at = now() WHERE id=$1`, job.ID)
	s.Require().NoError(err)
	_, err = s.queue.Claim(ctx)
	s.Require().NoError(err)
}

func (s *QueueSuite) TestRescheduleFailsJobOnceAttemptsExhausted() {
	ctx := context.Background()
	s.seedTranscript("exhaust-1")

	job, err := s.queue.Claim(ctx)
	s.Require().NoError(err)
	job.Attempts = job.MaxAttempts // pretend this was the last attempt

	s.Require().NoError(s.queue.Reschedule(ctx, job, errors.New("permanent boom")))

	var status string
	s.Require().NoError(s.pool.QueryRow(ctx,
		`SELECT status FROM jobs WHERE id=$1`, job.ID).Scan(&status))
	s.Equal("failed", status)

	_, err = s.queue.Claim(ctx)
	s.ErrorIs(err, worker.ErrNoJobs, "a failed job must not be reclaimed automatically")
}

func (s *QueueSuite) TestCompleteRecordsFilesAndWarnings() {
	ctx := context.Background()
	s.seedTranscript("complete-1")

	job, err := s.queue.Claim(ctx)
	s.Require().NoError(err)
	s.Require().NoError(s.queue.Complete(ctx, job.ID, []string{"people/willow.md"}, nil))

	var status string
	var files []byte
	var warnings []byte
	s.Require().NoError(s.pool.QueryRow(ctx,
		`SELECT status, files_written, warnings FROM jobs WHERE id=$1`, job.ID,
	).Scan(&status, &files, &warnings))

	s.Equal("completed", status)
	s.JSONEq(`["people/willow.md"]`, string(files))
	s.Nil(warnings, "an untroubled job leaves warnings NULL rather than []")
}

func (s *QueueSuite) TestCompleteWithWarningsUsesDistinctStatus() {
	ctx := context.Background()
	s.seedTranscript("complete-2")

	job, err := s.queue.Claim(ctx)
	s.Require().NoError(err)

	warnings := []map[string]string{{"fact": "x", "reason": "bad slug"}}
	s.Require().NoError(s.queue.Complete(ctx, job.ID, nil, warnings))

	var status string
	s.Require().NoError(s.pool.QueryRow(ctx,
		`SELECT status FROM jobs WHERE id=$1`, job.ID).Scan(&status))
	s.Equal("completed_with_warnings", status)
}

func (s *QueueSuite) TestCheckpointFreezesExtractionForReplay() {
	ctx := context.Background()
	s.seedTranscript("checkpoint-1")

	job, err := s.queue.Claim(ctx)
	s.Require().NoError(err)
	s.Nil(job.ExtractionResult, "a fresh job has no checkpoint")

	s.Require().NoError(s.queue.Checkpoint(ctx, job.ID, []byte(`[{"fact":"x"}]`)))
	s.Require().NoError(s.queue.Reschedule(ctx, job, errors.New("boom")))
	_, err = s.pool.Exec(ctx, `UPDATE jobs SET next_run_at = now() WHERE id=$1`, job.ID)
	s.Require().NoError(err)

	reclaimed, err := s.queue.Claim(ctx)
	s.Require().NoError(err)
	s.NotNil(reclaimed.ExtractionResult, "the retry must see the frozen plan and skip re-extraction")
	s.JSONEq(`[{"fact":"x"}]`, string(reclaimed.ExtractionResult))
}
