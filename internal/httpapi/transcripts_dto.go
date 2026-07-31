package httpapi

import (
	"encoding/json"
	"time"

	"engram/internal/transcripts"
)

type createResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	// CreatedAt maps to Transcript.IngestedAt — there is no created_at DB
	// column, this is a deliberate response-field vs DB-column naming
	// difference. Don't "fix" it by adding a real column.
	CreatedAt time.Time `json:"created_at"`
}

func toCreateResponse(t transcripts.Transcript, status string) createResponse {
	return createResponse{ID: t.ID, Status: status, CreatedAt: t.IngestedAt}
}

type messageDTO struct {
	Seq        int        `json:"seq"`
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	OccurredAt *time.Time `json:"occurred_at"`
}

func toMessageDTOs(msgs []transcripts.Message) []messageDTO {
	out := make([]messageDTO, len(msgs))
	for i, m := range msgs {
		out[i] = messageDTO{Seq: m.Seq, Role: m.Role, Content: m.Content, OccurredAt: m.OccurredAt}
	}
	return out
}

type getResponse struct {
	ID                 string          `json:"id"`
	UserID             string          `json:"user_id"`
	SelfRole           *string         `json:"self_role"`
	ConversationID     *string         `json:"conversation_id"`
	OccurredAt         time.Time       `json:"occurred_at"`
	IngestedAt         time.Time       `json:"ingested_at"`
	Metadata           json.RawMessage `json:"metadata"`
	MessageCount       int             `json:"message_count"`
	Status             string          `json:"status"`
	MemoryFilesWritten json.RawMessage `json:"memory_files_written"`
	Messages           []messageDTO    `json:"messages,omitempty"`
}

func toGetResponse(d transcripts.TranscriptDetail) getResponse {
	return getResponse{
		ID:                 d.ID,
		UserID:             d.UserID,
		SelfRole:           d.SelfRole,
		ConversationID:     d.ConversationID,
		OccurredAt:         d.OccurredAt,
		IngestedAt:         d.IngestedAt,
		Metadata:           d.Metadata,
		MessageCount:       d.MessageCount,
		Status:             d.JobStatus,
		MemoryFilesWritten: d.MemoryFilesWritten,
	}
}

type messagesListResponse struct {
	TranscriptID string       `json:"transcript_id"`
	Limit        int          `json:"limit"`
	Total        int          `json:"total"`
	NextCursor   *int         `json:"next_cursor"`
	HasMore      bool         `json:"has_more"`
	Messages     []messageDTO `json:"messages"`
}

type retryResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}
