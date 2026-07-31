//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"

	"engram/internal/transcripts"
)

type TranscriptSuite struct {
	suite.Suite
	store *transcripts.Store
	pool  *pgxpool.Pool
}

func TestTranscriptSuite(t *testing.T) {
	suite.Run(t, new(TranscriptSuite))
}

func (s *TranscriptSuite) SetupSuite() {
	s.pool = startPostgres(s.T())
	s.store = transcripts.NewStore(s.pool)
}

func (s *TranscriptSuite) input(key *string, hash string) transcripts.CreateInput {
	return transcripts.CreateInput{
		UserID:         testUserID,
		OccurredAt:     time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		Messages:       []transcripts.Message{{Seq: 1, Role: "user", Content: "hello"}},
		Metadata:       []byte(`{}`),
		IdempotencyKey: key,
		PayloadHash:    hash,
	}
}

// Ingest must be atomic across all three tables: a transcript is useless
// without its messages, and a transcript with no job would never be
// processed ("saved but never enqueued").
func (s *TranscriptSuite) TestIngestIsAtomicAcrossTables() {
	ctx := context.Background()

	result, err := s.store.Create(ctx, s.input(nil, "hash-atomic"))
	s.Require().NoError(err)
	s.False(result.Existed)

	detail, err := s.store.Get(ctx, result.Transcript.ID)
	s.Require().NoError(err)
	s.Equal(1, detail.MessageCount)
	// The job row is created in the same transaction, so Get's join finds it.
	s.Equal("pending", detail.JobStatus)

	messages, err := s.store.AllMessages(ctx, result.Transcript.ID)
	s.Require().NoError(err)
	s.Len(messages, 1)
}

func (s *TranscriptSuite) TestIdempotencyKeyReplaysSameTranscript() {
	ctx := context.Background()
	key := "idem-replay"

	first, err := s.store.Create(ctx, s.input(&key, "same-hash"))
	s.Require().NoError(err)
	s.False(first.Existed)

	second, err := s.store.Create(ctx, s.input(&key, "same-hash"))
	s.Require().NoError(err)
	s.True(second.Existed, "same key + same hash must replay, not insert")
	s.Equal(first.Transcript.ID, second.Transcript.ID)
}

func (s *TranscriptSuite) TestIdempotencyKeyConflictsOnDifferentPayload() {
	ctx := context.Background()
	key := "idem-conflict"

	_, err := s.store.Create(ctx, s.input(&key, "hash-a"))
	s.Require().NoError(err)

	_, err = s.store.Create(ctx, s.input(&key, "hash-b"))
	s.ErrorIs(err, transcripts.ErrIdempotencyConflict)
}

// The pre-check in Create is only an optimization; the DDL's unique
// constraint is the real guard. Concurrent requests with one key must
// still yield exactly one transcript.
func (s *TranscriptSuite) TestConcurrentSameKeyYieldsOneTranscript() {
	ctx := context.Background()
	key := "idem-race"

	const racers = 8
	ids := make(chan string, racers)
	errs := make(chan error, racers)
	start := make(chan struct{})

	for range racers {
		go func() {
			<-start
			result, err := s.store.Create(ctx, s.input(&key, "race-hash"))
			if err != nil {
				errs <- err
				return
			}
			ids <- result.Transcript.ID
		}()
	}
	close(start)

	seen := map[string]bool{}
	for range racers {
		select {
		case err := <-errs:
			s.Require().NoError(err, "no racer should fail: the unique violation must resolve to a replay")
		case id := <-ids:
			seen[id] = true
		}
	}
	s.Len(seen, 1, "all concurrent creates with one key must resolve to the same transcript")
}

func (s *TranscriptSuite) TestRetryOnlyAppliesToFailedJobs() {
	ctx := context.Background()

	result, err := s.store.Create(ctx, s.input(nil, "hash-retry"))
	s.Require().NoError(err)
	id := result.Transcript.ID

	// Freshly created jobs are pending, not failed.
	s.ErrorIs(s.store.Retry(ctx, id), transcripts.ErrJobNotFailed)

	_, err = s.pool.Exec(ctx, `UPDATE jobs SET status='failed', attempts=3 WHERE transcript_id=$1`, id)
	s.Require().NoError(err)

	s.Require().NoError(s.store.Retry(ctx, id))

	detail, err := s.store.Get(ctx, id)
	s.Require().NoError(err)
	s.Equal("pending", detail.JobStatus)
}

func (s *TranscriptSuite) TestRetryUnknownTranscript() {
	s.ErrorIs(s.store.Retry(context.Background(), "tr_missing"), transcripts.ErrNotFound)
}

// ListMessages uses keyset pagination; the boundary that matters is the
// page past the end, which must still report the true total.
func (s *TranscriptSuite) TestCursorPaginationBoundaries() {
	ctx := context.Background()

	in := s.input(nil, "hash-pagination")
	in.Messages = []transcripts.Message{
		{Seq: 1, Role: "user", Content: "one"},
		{Seq: 2, Role: "assistant", Content: "two"},
		{Seq: 3, Role: "user", Content: "three"},
	}
	result, err := s.store.Create(ctx, in)
	s.Require().NoError(err)
	id := result.Transcript.ID

	page, total, hasMore, err := s.store.ListMessages(ctx, id, nil, 2)
	s.Require().NoError(err)
	s.Len(page, 2)
	s.Equal(3, total)
	s.True(hasMore)

	after := page[len(page)-1].Seq
	page, total, hasMore, err = s.store.ListMessages(ctx, id, &after, 2)
	s.Require().NoError(err)
	s.Len(page, 1)
	s.Equal(3, total)
	s.False(hasMore)

	// Past the end: no rows, but total must still be correct — the
	// scalar-subquery total only rides along with a row, so this is the
	// case that exercises the fallback path.
	past := 99
	page, total, hasMore, err = s.store.ListMessages(ctx, id, &past, 2)
	s.Require().NoError(err)
	s.Empty(page)
	s.Equal(3, total)
	s.False(hasMore)
}

func (s *TranscriptSuite) TestListMessagesUnknownTranscript() {
	_, _, _, err := s.store.ListMessages(context.Background(), "tr_missing", nil, 10)
	assert.ErrorIs(s.T(), err, transcripts.ErrNotFound)
}

func (s *TranscriptSuite) TestMetadataRoundTripsThroughJSONB() {
	ctx := context.Background()

	in := s.input(nil, "hash-metadata")
	in.Metadata = []byte(`{"source":"claude","tags":["personal"]}`)
	result, err := s.store.Create(ctx, in)
	s.Require().NoError(err)

	detail, err := s.store.Get(ctx, result.Transcript.ID)
	s.Require().NoError(err)
	s.JSONEq(`{"source":"claude","tags":["personal"]}`, string(detail.Metadata))
}

func (s *TranscriptSuite) TestGetUnknownTranscript() {
	_, err := s.store.Get(context.Background(), "tr_missing")
	s.ErrorIs(err, transcripts.ErrNotFound)
}
