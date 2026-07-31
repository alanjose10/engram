// Package transcripts owns the Transcript API's domain logic: request
// validation, ID/hash generation, and Postgres persistence (PRD §4). It
// has no net/http dependency so it stays independently unit-testable and
// reusable by the M5 worker later.
package transcripts

import (
	"encoding/json"
	"time"
)

type Message struct {
	Seq        int
	Role       string
	Content    string
	OccurredAt *time.Time
}

type Transcript struct {
	ID             string
	UserID         string
	SelfRole       *string
	ConversationID *string
	OccurredAt     time.Time
	IngestedAt     time.Time
	Metadata       json.RawMessage
	PayloadHash    string
	MessageCount   int
}

// TranscriptDetail is a Transcript joined with its job row. jobs.transcript_id
// is UNIQUE and a job is always created alongside its transcript in
// Store.Create, so this join is always exactly one row and never needs to
// be a LEFT JOIN.
type TranscriptDetail struct {
	Transcript
	JobStatus          string // pending|processing|completed|completed_with_warnings|failed
	MemoryFilesWritten json.RawMessage
}

type CreateInput struct {
	UserID         string
	SelfRole       *string
	ConversationID *string
	OccurredAt     time.Time
	Messages       []Message
	Metadata       json.RawMessage
	IdempotencyKey *string
	PayloadHash    string
}

type CreateResult struct {
	Transcript Transcript
	JobStatus  string // "pending" for a fresh insert, the real current value on idempotent replay
	Existed    bool   // true => idempotent replay (200), false => new (201)
}
