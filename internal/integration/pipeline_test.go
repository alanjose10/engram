//go:build integration

package integration

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/suite"

	"engram/internal/llm"
	"engram/internal/memtree"
	"engram/internal/objectstore"
	"engram/internal/transcripts"
	"engram/internal/worker"
)

// faultyTree wraps the real Tree and fails Put once the trip count is
// reached. This is how the crash-replay test injects a mid-job failure
// deterministically, without killing a process (PRD §10).
type faultyTree struct {
	*objectstore.Tree
	failPutAfter int // fail the Nth Put onward; 0 disables
	puts         int
}

func (f *faultyTree) Put(ctx context.Context, path string, data []byte) error {
	f.puts++
	if f.failPutAfter > 0 && f.puts >= f.failPutAfter {
		return errors.New("injected object-store failure")
	}
	return f.Tree.Put(ctx, path, data)
}

type PipelineSuite struct {
	suite.Suite
	pool  *pgxpool.Pool
	store *transcripts.Store
	tree  *objectstore.Tree
	queue *worker.Queue
}

func TestPipelineSuite(t *testing.T) {
	suite.Run(t, new(PipelineSuite))
}

func (s *PipelineSuite) SetupSuite() {
	s.pool = startPostgres(s.T())
	s.store = transcripts.NewStore(s.pool)
	s.tree = startMinio(s.T())
	s.queue = worker.NewQueue(s.pool)
}

func (s *PipelineSuite) SetupTest() {
	_, err := s.pool.Exec(context.Background(),
		`TRUNCATE jobs, messages, transcripts RESTART IDENTITY CASCADE`)
	s.Require().NoError(err)
}

func (s *PipelineSuite) newWorker(tree worker.TreeStore, provider llm.Provider) *worker.Worker {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return worker.New(s.queue, s.store, tree, provider, logger)
}

// twoFileStub routes facts to two distinct files, so a failure between
// them leaves the job genuinely half-applied.
type twoFileStub struct{ transcriptID string }

func (t *twoFileStub) Extract(ctx context.Context, tr llm.Transcript, _ llm.TreeListing) ([]llm.Fact, error) {
	return []llm.Fact{
		{Fact: "Willow is a dog", Category: "people", Slug: "willow", TranscriptID: tr.ID, OccurredAt: tr.OccurredAt},
		{Fact: "Anna is a sister", Category: "people", Slug: "anna", TranscriptID: tr.ID, OccurredAt: tr.OccurredAt},
	}, nil
}

func (t *twoFileStub) Merge(ctx context.Context, body llm.FileBody, facts []llm.Fact, _ llm.TreeListing) (llm.FileBody, error) {
	return body, nil
}

func (s *PipelineSuite) seed(content string) string {
	result, err := s.store.Create(context.Background(), transcripts.CreateInput{
		UserID:      testUserID,
		OccurredAt:  time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		Messages:    []transcripts.Message{{Seq: 1, Role: "user", Content: content}},
		Metadata:    []byte(`{}`),
		PayloadHash: content,
	})
	s.Require().NoError(err)
	return result.Transcript.ID
}

func (s *PipelineSuite) TestHappyPathWritesMemoryFile() {
	ctx := context.Background()
	id := s.seed("I am moving to Berlin in September")

	w := s.newWorker(s.tree, llm.NewStub())
	claimed, err := w.ProcessOne(ctx)
	s.Require().NoError(err)
	s.True(claimed)

	detail, err := s.store.Get(ctx, id)
	s.Require().NoError(err)
	s.Equal("completed", detail.JobStatus)

	raw, err := s.tree.Get(ctx, objectstore.UserPath(testUserID, "knowledge/stub-notes.md"))
	s.Require().NoError(err)

	file, err := memtree.ParseFile(raw)
	s.Require().NoError(err)
	s.Contains(file.Body, "moving to Berlin")
	s.Contains(file.SourceTranscripts, id, "the ledger must record the source transcript")
	s.Contains(file.Body, "^"+id, "every fact line carries provenance")
}

// The crash-replay guarantee (PRD §10): the object store fails after the
// first file is written, and the retry writes exactly the missing file —
// no duplicates in the one that succeeded, no gap in the one that didn't.
func (s *PipelineSuite) TestCrashReplayWritesExactlyTheMissingFile() {
	ctx := context.Background()
	id := s.seed("crash replay case")

	faulty := &faultyTree{Tree: s.tree, failPutAfter: 2}
	w := s.newWorker(faulty, &twoFileStub{})

	// First pass: first Put succeeds, second fails -> job rescheduled.
	_, err := w.ProcessOne(ctx)
	s.Require().NoError(err)

	var status string
	s.Require().NoError(s.pool.QueryRow(ctx,
		`SELECT status FROM jobs WHERE transcript_id=$1`, id).Scan(&status))
	s.Equal("pending", status, "a mid-job failure returns the job to pending, not failed")

	_, err = s.tree.Get(ctx, objectstore.UserPath(testUserID, "people/willow.md"))
	s.Require().NoError(err, "the first file was written before the fault")
	_, err = s.tree.Get(ctx, objectstore.UserPath(testUserID, "people/anna.md"))
	s.ErrorIs(err, objectstore.ErrNotFound, "the second file must be missing after the fault")

	// Make it due again and retry with a healthy store.
	_, err = s.pool.Exec(ctx, `UPDATE jobs SET next_run_at = now() WHERE transcript_id=$1`, id)
	s.Require().NoError(err)

	healthy := s.newWorker(s.tree, &twoFileStub{})
	_, err = healthy.ProcessOne(ctx)
	s.Require().NoError(err)

	detail, err := s.store.Get(ctx, id)
	s.Require().NoError(err)
	s.Equal("completed", detail.JobStatus)

	// The already-written file must be untouched — the ledger check skips
	// it rather than appending the same facts twice.
	willow, err := s.tree.Get(ctx, objectstore.UserPath(testUserID, "people/willow.md"))
	s.Require().NoError(err)
	s.Equal(1, strings.Count(string(willow), "Willow is a dog"), "no duplicate facts on replay")

	// The missing file is now present.
	anna, err := s.tree.Get(ctx, objectstore.UserPath(testUserID, "people/anna.md"))
	s.Require().NoError(err)
	s.Contains(string(anna), "Anna is a sister")
}

// Both idempotency layers together: reprocessing a completed job must be
// a no-op — the checkpoint skips extraction, the ledger skips the write.
func (s *PipelineSuite) TestReprocessingIsIdempotent() {
	ctx := context.Background()
	id := s.seed("idempotent reprocessing")

	w := s.newWorker(s.tree, llm.NewStub())
	_, err := w.ProcessOne(ctx)
	s.Require().NoError(err)

	before, err := s.tree.Get(ctx, objectstore.UserPath(testUserID, "knowledge/stub-notes.md"))
	s.Require().NoError(err)

	// Force the job back into the claim set, as a stale-lock reap would.
	_, err = s.pool.Exec(ctx,
		`UPDATE jobs SET status='pending', next_run_at=now() WHERE transcript_id=$1`, id)
	s.Require().NoError(err)

	_, err = w.ProcessOne(ctx)
	s.Require().NoError(err)

	after, err := s.tree.Get(ctx, objectstore.UserPath(testUserID, "knowledge/stub-notes.md"))
	s.Require().NoError(err)
	s.Equal(string(before), string(after), "replay must not modify the file at all")
}

// An empty extraction is a legitimate outcome, not a failure.
func (s *PipelineSuite) TestEmptyExtractionCompletesCheaply() {
	ctx := context.Background()
	id := s.seed("chitchat only")

	stub := llm.NewStub()
	stub.Register(id, nil) // fixture: nothing meets the bar

	w := s.newWorker(s.tree, stub)
	_, err := w.ProcessOne(ctx)
	s.Require().NoError(err)

	detail, err := s.store.Get(ctx, id)
	s.Require().NoError(err)
	s.Equal("completed", detail.JobStatus)
}

// Facts routed to an illegal path must surface as warnings on the job,
// never be dropped silently.
func (s *PipelineSuite) TestInvalidFactsSurfaceAsWarnings() {
	ctx := context.Background()
	id := s.seed("invalid routing case")

	stub := llm.NewStub()
	stub.Register(id, []llm.Fact{
		{Fact: "bad category", Category: "hobbies", Slug: "skiing", TranscriptID: id, OccurredAt: time.Now().UTC()},
		{Fact: "good fact", Category: "people", Slug: "anna", TranscriptID: id, OccurredAt: time.Now().UTC()},
	})

	w := s.newWorker(s.tree, stub)
	_, err := w.ProcessOne(ctx)
	s.Require().NoError(err)

	var status string
	var warnings []byte
	s.Require().NoError(s.pool.QueryRow(ctx,
		`SELECT status, warnings FROM jobs WHERE transcript_id=$1`, id).Scan(&status, &warnings))

	s.Equal("completed_with_warnings", status)
	s.Contains(string(warnings), "hobbies", "the rejected fact must be recorded, not dropped")

	// The valid fact still landed.
	_, err = s.tree.Get(ctx, objectstore.UserPath(testUserID, "people/anna.md"))
	s.Require().NoError(err)
}

// events/ is append-only by construction: the worker appends code-rendered
// lines rather than routing through the merge model at all.
func (s *PipelineSuite) TestEventsAreAppendedNotMerged() {
	ctx := context.Background()
	occurred := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

	first := s.seed("first event")
	stub := llm.NewStub()
	stub.Register(first, []llm.Fact{
		{Fact: "Moved to Berlin", Category: "events", Slug: "2026-09-berlin", TranscriptID: first, OccurredAt: occurred},
	})
	w := s.newWorker(s.tree, stub)
	_, err := w.ProcessOne(ctx)
	s.Require().NoError(err)

	second := s.seed("second event")
	stub.Register(second, []llm.Fact{
		{Fact: "Signed the lease", Category: "events", Slug: "2026-09-berlin", TranscriptID: second, OccurredAt: occurred},
	})
	_, err = w.ProcessOne(ctx)
	s.Require().NoError(err)

	raw, err := s.tree.Get(ctx, objectstore.UserPath(testUserID, "events/2026-09-berlin.md"))
	s.Require().NoError(err)
	file, err := memtree.ParseFile(raw)
	s.Require().NoError(err)

	s.Contains(file.Body, "Moved to Berlin", "the earlier entry survives")
	s.Contains(file.Body, "Signed the lease")
	s.Len(file.SourceTranscripts, 2, "the ledger accumulates both transcripts")
}
