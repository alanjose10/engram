package transcripts

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/oklog/ulid/v2"
)

// defaultMaxAttempts mirrors the jobs table's own DEFAULT 3 (PRD §8),
// used when a Store's MaxAttempts is left unset.
const defaultMaxAttempts = 3

type Store struct {
	pool *pgxpool.Pool

	// MaxAttempts is stamped onto every job Create enqueues (PRD §11's
	// "retry/backoff settings" config knob, WORKER_MAX_ATTEMPTS). Exported
	// and mutable rather than a constructor parameter so existing
	// NewStore(pool) call sites keep compiling unchanged; callers that
	// want a non-default value set it right after construction.
	MaxAttempts int
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, MaxAttempts: defaultMaxAttempts}
}

// transcriptColumns is the canonical, ordered column list shared by every
// query that reads a transcript row, paired with scanTranscript below so
// the column list and its Scan() order can never drift apart. Qualified
// with a "t." prefix so it works both in the JOIN queries (which alias
// transcripts as t) and in Create's RETURNING (which aliases its INSERT
// target as t for the same reason).
const transcriptColumns = "t.id, t.user_id, t.self_role, t.conversation_id, t.occurred_at, t.ingested_at, t.metadata, t.payload_hash, t.message_count"

// scanTranscript scans the transcriptColumns columns into t, followed by
// any additional columns a specific query selects beyond those (e.g. a
// joined job's status).
func scanTranscript(row pgx.Row, t *Transcript, extra ...any) error {
	args := append([]any{&t.ID, &t.UserID, &t.SelfRole, &t.ConversationID, &t.OccurredAt, &t.IngestedAt, &t.Metadata, &t.PayloadHash, &t.MessageCount}, extra...)
	return row.Scan(args...)
}

// idempotencyKeyConstraint must match the explicit constraint name given
// to transcripts.idempotency_key's UNIQUE constraint in
// internal/db/migrations/0001_init.sql.
const idempotencyKeyConstraint = "transcripts_idempotency_key_uniq"

// Create inserts a transcript, its messages, and its job row in one
// transaction, honoring Idempotency-Key semantics (PRD §4) when
// in.IdempotencyKey is set.
func (s *Store) Create(ctx context.Context, in CreateInput) (CreateResult, error) {
	if in.IdempotencyKey != nil {
		existing, status, err := s.findByIdempotencyKey(ctx, *in.IdempotencyKey)
		switch {
		case err == nil:
			return resolveReplay(existing, status, in.PayloadHash)
		case !errors.Is(err, ErrNotFound):
			return CreateResult{}, err
		}
		// ErrNotFound: no existing transcript for this key, fall through to insert.
	}

	id := "tr_" + ulid.Make().String()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CreateResult{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) // no-op once Commit has succeeded

	var t Transcript
	row := tx.QueryRow(ctx, `
		INSERT INTO transcripts AS t (id, user_id, self_role, conversation_id, occurred_at, metadata, idempotency_key, payload_hash, message_count)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8, $9)
		RETURNING `+transcriptColumns,
		id, in.UserID, in.SelfRole, in.ConversationID, in.OccurredAt, []byte(in.Metadata), in.IdempotencyKey, in.PayloadHash, len(in.Messages),
	)
	if err := scanTranscript(row, &t); err != nil {
		var pgErr *pgconn.PgError
		if in.IdempotencyKey != nil && errors.As(err, &pgErr) &&
			pgErr.Code == "23505" && pgErr.ConstraintName == idempotencyKeyConstraint {
			// Lost a race against a concurrent request with the same key;
			// the pre-check above was only an optimization, so resolve it
			// exactly as that path does. Roll back first: the failed INSERT
			// left tx aborted (so it can't be reused) and still holding a
			// pool connection, and findByIdempotencyKey below acquires a
			// second connection via s.pool. Under enough concurrent racers,
			// every connection ends up pinned by an open tx waiting on a
			// connection that only frees when another blocked tx rolls
			// back — a pool deadlock. Releasing this tx's connection
			// before requerying avoids it.
			_ = tx.Rollback(ctx)
			existing, status, ferr := s.findByIdempotencyKey(ctx, *in.IdempotencyKey)
			if ferr != nil {
				return CreateResult{}, ferr
			}
			return resolveReplay(existing, status, in.PayloadHash)
		}
		return CreateResult{}, fmt.Errorf("insert transcript: %w", err)
	}

	batch := &pgx.Batch{}
	for _, m := range in.Messages {
		batch.Queue(`
			INSERT INTO messages (transcript_id, seq, role, content, occurred_at)
			VALUES ($1, $2, $3, $4, $5)
		`, id, m.Seq, m.Role, m.Content, m.OccurredAt)
	}
	br := tx.SendBatch(ctx, batch)
	for range in.Messages {
		if _, err := br.Exec(); err != nil {
			br.Close()
			return CreateResult{}, fmt.Errorf("insert message: %w", err)
		}
	}
	if err := br.Close(); err != nil {
		return CreateResult{}, fmt.Errorf("close message batch: %w", err)
	}

	if _, err := tx.Exec(ctx, `INSERT INTO jobs (transcript_id, max_attempts) VALUES ($1, $2)`, id, s.MaxAttempts); err != nil {
		return CreateResult{}, fmt.Errorf("insert job: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return CreateResult{}, fmt.Errorf("commit: %w", err)
	}

	return CreateResult{Transcript: t, JobStatus: "pending"}, nil
}

// resolveReplay is the single place that decides, for a given existing
// transcript sharing an Idempotency-Key, whether a request is a replay of
// it (same payload hash) or a genuine conflict (different hash). Used by
// both Create's pre-check and its unique-violation race-recovery path so
// the two can never diverge.
func resolveReplay(existing Transcript, status string, payloadHash string) (CreateResult, error) {
	if existing.PayloadHash == payloadHash {
		return CreateResult{Transcript: existing, JobStatus: status, Existed: true}, nil
	}
	return CreateResult{}, ErrIdempotencyConflict
}

func (s *Store) findByIdempotencyKey(ctx context.Context, key string) (Transcript, string, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+transcriptColumns+`, j.status
		FROM transcripts t JOIN jobs j ON j.transcript_id = t.id
		WHERE t.idempotency_key = $1
	`, key)

	var t Transcript
	var status string
	if err := scanTranscript(row, &t, &status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Transcript{}, "", ErrNotFound
		}
		return Transcript{}, "", fmt.Errorf("find by idempotency key: %w", err)
	}
	return t, status, nil
}

func (s *Store) Get(ctx context.Context, id string) (TranscriptDetail, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+transcriptColumns+`, j.status, j.files_written
		FROM transcripts t JOIN jobs j ON j.transcript_id = t.id
		WHERE t.id = $1
	`, id)

	var d TranscriptDetail
	if err := scanTranscript(row, &d.Transcript, &d.JobStatus, &d.MemoryFilesWritten); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TranscriptDetail{}, ErrNotFound
		}
		return TranscriptDetail{}, fmt.Errorf("get transcript: %w", err)
	}
	return d, nil
}

const messagesPageQuery = `
	SELECT seq, role, content, occurred_at,
	       (SELECT count(*) FROM messages WHERE transcript_id = $1) AS total
	FROM messages
	WHERE transcript_id = $1`

// ListMessages returns one page of a transcript's messages using keyset
// (cursor) pagination on seq: WHERE seq > after ORDER BY seq LIMIT limit.
// This rides the messages primary key (transcript_id, seq) directly with
// no scanned-and-discarded rows, unlike OFFSET pagination. after == nil
// means "from the start". hasMore is derived by fetching one extra row.
//
// The true total (independent of the cursor) rides along as a per-row
// scalar subquery so the common case (page has at least one row) costs a
// single round trip instead of a separate existence check + count query.
// That subquery only comes back attached to a row, though, so an empty
// page falls back to two more queries to tell "cursor is past the end of
// a real transcript" (total > 0) apart from "transcript doesn't exist".
func (s *Store) ListMessages(ctx context.Context, id string, after *int, limit int) ([]Message, int, bool, error) {
	var rows pgx.Rows
	var err error
	if after == nil {
		rows, err = s.pool.Query(ctx, messagesPageQuery+` ORDER BY seq LIMIT $2`, id, limit+1)
	} else {
		rows, err = s.pool.Query(ctx, messagesPageQuery+` AND seq > $2 ORDER BY seq LIMIT $3`, id, *after, limit+1)
	}
	if err != nil {
		return nil, 0, false, fmt.Errorf("list messages: %w", err)
	}

	var messages []Message
	var total int
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.Seq, &m.Role, &m.Content, &m.OccurredAt, &total); err != nil {
			rows.Close()
			return nil, 0, false, fmt.Errorf("scan message: %w", err)
		}
		messages = append(messages, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, false, fmt.Errorf("iterate messages: %w", err)
	}

	if len(messages) == 0 {
		exists, err := s.transcriptExists(ctx, id)
		if err != nil {
			return nil, 0, false, err
		}
		if !exists {
			return nil, 0, false, ErrNotFound
		}
		total, err := s.countMessages(ctx, id)
		if err != nil {
			return nil, 0, false, err
		}
		return nil, total, false, nil
	}

	hasMore := len(messages) > limit
	if hasMore {
		messages = messages[:limit]
	}
	return messages, total, hasMore, nil
}

func (s *Store) transcriptExists(ctx context.Context, id string) (bool, error) {
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM transcripts WHERE id=$1)`, id).Scan(&exists); err != nil {
		return false, fmt.Errorf("check transcript exists: %w", err)
	}
	return exists, nil
}

func (s *Store) countMessages(ctx context.Context, id string) (int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM messages WHERE transcript_id=$1`, id).Scan(&total); err != nil {
		return 0, fmt.Errorf("count messages: %w", err)
	}
	return total, nil
}

// AllMessages returns every message for a transcript, unpaginated. It's
// used only by GET /transcripts/:id?include_messages=true, called right
// after a successful Get, so it doesn't re-check transcript existence.
func (s *Store) AllMessages(ctx context.Context, id string) ([]Message, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT seq, role, content, occurred_at FROM messages
		WHERE transcript_id = $1 ORDER BY seq
	`, id)
	if err != nil {
		return nil, fmt.Errorf("list all messages: %w", err)
	}
	defer rows.Close()

	return scanMessages(rows)
}

func scanMessages(rows pgx.Rows) ([]Message, error) {
	var messages []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.Seq, &m.Role, &m.Content, &m.OccurredAt); err != nil {
			return nil, fmt.Errorf("scan message: %w", err)
		}
		messages = append(messages, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate messages: %w", err)
	}
	return messages, nil
}

// Retry resets a failed job back to pending. The UPDATE's WHERE clause is
// itself the source of truth for the state transition (no separate
// check-then-act race); a follow-up SELECT only runs to pick the right
// error when it affected zero rows.
func (s *Store) Retry(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `
		UPDATE jobs SET status = 'pending', attempts = 0, next_run_at = now(),
		                last_error = NULL, locked_at = NULL, updated_at = now()
		WHERE transcript_id = $1 AND status = 'failed'
	`, id)
	if err != nil {
		return fmt.Errorf("retry job: %w", err)
	}
	if ct.RowsAffected() == 1 {
		return nil
	}

	// Job rows are always created 1:1 with a transcript inside Create, so
	// "no job row" and "no transcript" are equivalent here.
	var status string
	err = s.pool.QueryRow(ctx, `SELECT status FROM jobs WHERE transcript_id = $1`, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("check job status: %w", err)
	}
	return ErrJobNotFailed
}
