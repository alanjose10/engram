//go:build integration

package integration

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/suite"

	"engram/internal/llm"
	"engram/internal/objectstore"
	"engram/internal/transcripts"
	"engram/internal/worker"
)

// timingInterval records when one job's (slow, instrumented) extraction
// ran, and for which user — the raw material for asserting cross-user
// overlap and same-user non-overlap.
type timingInterval struct {
	userID     string
	start, end time.Time
}

func overlaps(a, b timingInterval) bool {
	return a.start.Before(b.end) && b.start.Before(a.end)
}

// timingStubProvider is a slow, instrumented llm.Provider: Extract sleeps
// briefly and records which user_id's job ran when, so cross-user
// parallelism and same-user serialization are directly observable rather
// than inferred from wall-clock luck. It returns no facts, so jobs
// complete cheaply once timed — this suite is about claim/lock scheduling,
// not the apply stage (already covered by PipelineSuite).
type timingStubProvider struct {
	mu        sync.Mutex
	userOf    map[string]string // transcriptID -> userID, populated at seed time
	intervals []timingInterval
}

func (p *timingStubProvider) register(transcriptID, userID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.userOf == nil {
		p.userOf = make(map[string]string)
	}
	p.userOf[transcriptID] = userID
}

func (p *timingStubProvider) Extract(ctx context.Context, t llm.Transcript, _ llm.TreeListing) ([]llm.Fact, error) {
	p.mu.Lock()
	userID := p.userOf[t.ID]
	p.mu.Unlock()

	start := time.Now()
	time.Sleep(150 * time.Millisecond)
	end := time.Now()

	p.mu.Lock()
	p.intervals = append(p.intervals, timingInterval{userID: userID, start: start, end: end})
	p.mu.Unlock()

	return nil, nil
}

func (p *timingStubProvider) Merge(ctx context.Context, body llm.FileBody, _ []llm.Fact, _ llm.TreeListing) (llm.FileBody, error) {
	return body, nil
}

func (p *timingStubProvider) snapshot() []timingInterval {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]timingInterval, len(p.intervals))
	copy(out, p.intervals)
	return out
}

type UserParallelismSuite struct {
	suite.Suite
	pool  *pgxpool.Pool
	store *transcripts.Store
	tree  *objectstore.Tree
	queue *worker.Queue
}

func TestUserParallelismSuite(t *testing.T) {
	suite.Run(t, new(UserParallelismSuite))
}

func (s *UserParallelismSuite) SetupSuite() {
	s.pool = startPostgres(s.T())
	s.store = transcripts.NewStore(s.pool)
	s.tree = startMinio(s.T())
	s.queue = worker.NewQueue(s.pool)
}

func (s *UserParallelismSuite) SetupTest() {
	_, err := s.pool.Exec(context.Background(),
		`TRUNCATE jobs, messages, transcripts RESTART IDENTITY CASCADE`)
	s.Require().NoError(err)
}

func (s *UserParallelismSuite) seed(userID, content string) string {
	result, err := s.store.Create(context.Background(), transcripts.CreateInput{
		UserID:      userID,
		OccurredAt:  time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		Messages:    []transcripts.Message{{Seq: 1, Role: "user", Content: content}},
		Metadata:    []byte(`{}`),
		PayloadHash: content,
	})
	s.Require().NoError(err)
	return result.Transcript.ID
}

func (s *UserParallelismSuite) newWorker(provider llm.Provider) *worker.Worker {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return worker.New(s.queue, s.store, s.tree, provider, logger)
}

// runWorkers runs n independent *worker.Worker instances concurrently,
// each looping ProcessOne until the queue is drained. This is a faithful
// proxy for real separate OS processes: pg_try_advisory_lock is scoped to
// the Postgres session (the pooled connection) a caller holds, not to the
// calling OS process, so goroutines sharing one pool exercise identical
// locking behavior to N real worker processes racing the same database.
func (s *UserParallelismSuite) runWorkers(n int, provider llm.Provider) {
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := s.newWorker(provider)
			ctx := context.Background()
			for {
				claimed, err := w.ProcessOne(ctx)
				s.Require().NoError(err)
				if !claimed {
					return
				}
			}
		}()
	}
	wg.Wait()
}

func (s *UserParallelismSuite) TestDifferentUsersRunConcurrently() {
	provider := &timingStubProvider{}
	for _, userID := range []string{"alice", "bob", "carol"} {
		for i := range 2 {
			id := s.seed(userID, userID+" content "+string(rune('a'+i)))
			provider.register(id, userID)
		}
	}

	s.runWorkers(4, provider)

	intervals := provider.snapshot()
	s.Len(intervals, 6, "all 6 jobs across 3 users must have run")

	found := false
	for i := range intervals {
		for j := i + 1; j < len(intervals); j++ {
			if intervals[i].userID != intervals[j].userID && overlaps(intervals[i], intervals[j]) {
				found = true
			}
		}
	}
	s.True(found, "at least one pair of different users' extractions must overlap; got %+v", intervals)
}

func (s *UserParallelismSuite) TestSameUserJobsNeverOverlap() {
	provider := &timingStubProvider{}
	for i := range 4 {
		id := s.seed("dana", "content "+string(rune('a'+i)))
		provider.register(id, "dana")
	}

	s.runWorkers(4, provider)

	intervals := provider.snapshot()
	s.Len(intervals, 4, "all 4 of dana's jobs must have run")

	for i := range intervals {
		for j := i + 1; j < len(intervals); j++ {
			s.False(overlaps(intervals[i], intervals[j]),
				"same-user jobs must never overlap, got %+v and %+v", intervals[i], intervals[j])
		}
	}
}

// TestLockContentionRequeuesWithoutBurningAttempts is whitebox: it drives
// Queue directly rather than through a Worker, so the requeue path (lost a
// lock race) is asserted precisely against the DB row rather than inferred
// from timing.
func (s *UserParallelismSuite) TestLockContentionRequeuesWithoutBurningAttempts() {
	ctx := context.Background()
	s.seed("shared-user", "job one")
	s.seed("shared-user", "job two")

	job1, err := s.queue.Claim(ctx)
	s.Require().NoError(err)
	s.Equal("shared-user", job1.UserID)

	acquired1, unlock1, err := s.queue.TryLockUser(ctx, job1.UserID)
	s.Require().NoError(err)
	s.Require().True(acquired1)

	job2, err := s.queue.Claim(ctx)
	s.Require().NoError(err)
	s.Equal("shared-user", job2.UserID)
	s.Equal(1, job2.Attempts, "claim increments attempts before the lock is even attempted")

	// job1's user is already locked, so a second attempt for the same
	// user must fail — proven directly, not inferred from a Worker run.
	acquired2, unlock2, err := s.queue.TryLockUser(ctx, job2.UserID)
	s.Require().NoError(err)
	s.Require().False(acquired2)
	s.Nil(unlock2)

	s.Require().NoError(s.queue.Requeue(ctx, job2.ID))

	var status string
	var lockedAt *time.Time
	var futureRun bool
	var attempts int
	s.Require().NoError(s.pool.QueryRow(ctx,
		`SELECT status, locked_at, next_run_at > now(), attempts FROM jobs WHERE id=$1`, job2.ID,
	).Scan(&status, &lockedAt, &futureRun, &attempts))
	s.Equal("pending", status)
	s.Nil(lockedAt)
	s.False(futureRun, "requeue must not back off, unlike Reschedule")
	s.Equal(0, attempts, "requeue must undo Claim's attempts++ (floored at 0)")

	unlock1()

	reclaimed, err := s.queue.Claim(ctx)
	s.Require().NoError(err)
	s.Equal(job2.ID, reclaimed.ID, "once unlocked, the requeued job is immediately claimable again")
}
