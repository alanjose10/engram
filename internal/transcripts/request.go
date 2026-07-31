package transcripts

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type createRequest struct {
	UserID         string           `json:"user_id"`
	SelfRole       *string          `json:"self_role"`
	ConversationID *string          `json:"conversation_id"`
	OccurredAt     *string          `json:"occurred_at"`
	Messages       []messageRequest `json:"messages"`
	Metadata       json.RawMessage  `json:"metadata"`
	Text           *string          `json:"text"`
}

type messageRequest struct {
	Seq        int     `json:"seq"`
	Role       string  `json:"role"`
	Content    string  `json:"content"`
	OccurredAt *string `json:"occurred_at"`
}

// ParseCreateInput decodes and validates a raw POST /transcripts body. now
// is injected (rather than reading time.Now() internally) so this stays a
// pure, deterministic function for unit testing.
func ParseCreateInput(body []byte, now time.Time) (CreateInput, *ValidationError) {
	var req createRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return CreateInput{}, &ValidationError{Code: "invalid_json", Message: err.Error()}
	}

	if strings.TrimSpace(req.UserID) == "" {
		return CreateInput{}, &ValidationError{Code: "missing_user_id", Field: "user_id", Message: "user_id must not be empty"}
	}
	if len(req.UserID) > MaxUserIDBytes {
		return CreateInput{}, &ValidationError{Code: "user_id_too_long", Field: "user_id", Message: "user_id exceeds 128 bytes"}
	}

	if req.Text != nil && len(req.Messages) > 0 {
		return CreateInput{}, &ValidationError{
			Code: "invalid_request", Field: "text",
			Message: "text and messages are mutually exclusive",
		}
	}

	var messages []Message
	if req.Text != nil {
		if strings.TrimSpace(*req.Text) == "" {
			return CreateInput{}, &ValidationError{Code: "empty_transcript", Field: "text", Message: "text must not be empty"}
		}
		if len(*req.Text) > MaxMessageContentBytes {
			return CreateInput{}, &ValidationError{Code: "content_too_large", Field: "text", Message: "text exceeds 100KB"}
		}
		messages = []Message{{Seq: 1, Role: "text", Content: *req.Text}}
	} else {
		msgs, verr := parseMessages(req.Messages)
		if verr != nil {
			return CreateInput{}, verr
		}
		messages = msgs
	}

	occurredAt := now
	if req.OccurredAt != nil {
		t, err := time.Parse(time.RFC3339, *req.OccurredAt)
		if err != nil {
			return CreateInput{}, &ValidationError{Code: "invalid_occurred_at", Field: "occurred_at", Message: "occurred_at must be RFC3339"}
		}
		occurredAt = t
	}

	metadata, verr := parseMetadata(req.Metadata)
	if verr != nil {
		return CreateInput{}, verr
	}

	if req.SelfRole != nil {
		matched := false
		for _, m := range messages {
			if m.Role == *req.SelfRole {
				matched = true
				break
			}
		}
		if !matched {
			return CreateInput{}, &ValidationError{Code: "self_role_not_found", Field: "self_role", Message: "self_role does not match any message role"}
		}
	}

	return CreateInput{
		UserID:         req.UserID,
		SelfRole:       req.SelfRole,
		ConversationID: req.ConversationID,
		OccurredAt:     occurredAt,
		Messages:       messages,
		Metadata:       metadata,
	}, nil
}

func parseMessages(reqMessages []messageRequest) ([]Message, *ValidationError) {
	if len(reqMessages) == 0 {
		return nil, &ValidationError{Code: "empty_transcript", Field: "messages", Message: "messages must not be empty"}
	}

	seen := make(map[int]bool, len(reqMessages))
	messages := make([]Message, 0, len(reqMessages))
	for i, m := range reqMessages {
		field := fmt.Sprintf("messages[%d]", i)

		if seen[m.Seq] {
			return nil, &ValidationError{Code: "duplicate_seq", Field: field + ".seq", Message: "seq values must be unique"}
		}
		seen[m.Seq] = true

		if strings.TrimSpace(m.Role) == "" || len(m.Role) > MaxRoleBytes {
			return nil, &ValidationError{Code: "invalid_role", Field: field + ".role", Message: "role must be non-empty"}
		}
		if m.Content == "" {
			return nil, &ValidationError{Code: "empty_content", Field: field + ".content", Message: "content must not be empty"}
		}
		if len(m.Content) > MaxMessageContentBytes {
			return nil, &ValidationError{Code: "content_too_large", Field: field + ".content", Message: "content exceeds 100KB"}
		}

		var occurredAt *time.Time
		if m.OccurredAt != nil {
			t, err := time.Parse(time.RFC3339, *m.OccurredAt)
			if err != nil {
				return nil, &ValidationError{Code: "invalid_occurred_at", Field: field + ".occurred_at", Message: "occurred_at must be RFC3339"}
			}
			occurredAt = &t
		}

		messages = append(messages, Message{Seq: m.Seq, Role: m.Role, Content: m.Content, OccurredAt: occurredAt})
	}

	return messages, nil
}

func parseMetadata(raw json.RawMessage) (json.RawMessage, *ValidationError) {
	if len(raw) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if len(raw) > MaxMetadataBytes {
		return nil, &ValidationError{Code: "metadata_too_large", Field: "metadata", Message: "metadata exceeds 16KB"}
	}

	// A JSON object decodes to a non-nil map even when empty ({}); a JSON
	// null is a documented no-op for json.Unmarshal into a map and leaves
	// obj nil without an error, so obj == nil after a successful decode
	// means the input was null (or another non-object scalar Unmarshal
	// happens to accept), which must still be rejected here.
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, &ValidationError{Code: "invalid_metadata", Field: "metadata", Message: "metadata must be a JSON object"}
	}

	return raw, nil
}
