package transcripts

import (
	"strings"
	"testing"
	"time"
)

var fixedNow = time.Date(2026, 7, 21, 12, 0, 0, 0, time.UTC)

func TestParseCreateInput_ValidationErrors(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantCode string
	}{
		{
			name:     "missing user_id",
			body:     `{"messages":[{"seq":1,"role":"user","content":"hi"}]}`,
			wantCode: "missing_user_id",
		},
		{
			name:     "whitespace-only user_id",
			body:     `{"user_id":"   ","messages":[{"seq":1,"role":"user","content":"hi"}]}`,
			wantCode: "missing_user_id",
		},
		{
			name:     "user_id over 128 bytes",
			body:     `{"user_id":"` + strings.Repeat("u", 129) + `","messages":[{"seq":1,"role":"user","content":"hi"}]}`,
			wantCode: "user_id_too_long",
		},
		{
			name:     "empty messages array",
			body:     `{"user_id":"u1","messages": []}`,
			wantCode: "empty_transcript",
		},
		{
			name:     "duplicate seq",
			body:     `{"user_id":"u1","messages": [{"seq":1,"role":"user","content":"a"},{"seq":1,"role":"user","content":"b"}]}`,
			wantCode: "duplicate_seq",
		},
		{
			name:     "message content over 100KB",
			body:     `{"user_id":"u1","messages": [{"seq":1,"role":"user","content":"` + strings.Repeat("x", 100*1024+1) + `"}]}`,
			wantCode: "content_too_large",
		},
		{
			name:     "malformed top-level occurred_at",
			body:     `{"user_id":"u1","occurred_at":"not-a-date","messages":[{"seq":1,"role":"user","content":"hi"}]}`,
			wantCode: "invalid_occurred_at",
		},
		{
			name:     "malformed per-message occurred_at",
			body:     `{"user_id":"u1","messages":[{"seq":1,"role":"user","content":"hi","occurred_at":"not-a-date"}]}`,
			wantCode: "invalid_occurred_at",
		},
		{
			name:     "metadata over 16KB",
			body:     `{"user_id":"u1","messages":[{"seq":1,"role":"user","content":"hi"}],"metadata":{"blob":"` + strings.Repeat("x", 16*1024+1) + `"}}`,
			wantCode: "metadata_too_large",
		},
		{
			name:     "metadata as JSON array",
			body:     `{"user_id":"u1","messages":[{"seq":1,"role":"user","content":"hi"}],"metadata":[1,2,3]}`,
			wantCode: "invalid_metadata",
		},
		{
			name:     "text and messages both present",
			body:     `{"user_id":"u1","text":"hi","messages":[{"seq":1,"role":"user","content":"hi"}]}`,
			wantCode: "invalid_request",
		},
		{
			name:     "empty text shorthand",
			body:     `{"user_id":"u1","text":"   "}`,
			wantCode: "empty_transcript",
		},
		{
			name:     "text shorthand over 100KB",
			body:     `{"user_id":"u1","text":"` + strings.Repeat("x", 100*1024+1) + `"}`,
			wantCode: "content_too_large",
		},
		{
			name:     "metadata null",
			body:     `{"user_id":"u1","messages":[{"seq":1,"role":"user","content":"hi"}],"metadata":null}`,
			wantCode: "invalid_metadata",
		},
		{
			name:     "invalid json",
			body:     `not json`,
			wantCode: "invalid_json",
		},
		{
			name:     "empty role",
			body:     `{"user_id":"u1","messages":[{"seq":1,"role":"","content":"hi"}]}`,
			wantCode: "invalid_role",
		},
		{
			name:     "empty content",
			body:     `{"user_id":"u1","messages":[{"seq":1,"role":"user","content":""}]}`,
			wantCode: "empty_content",
		},
		{
			name:     "self_role matches no message role",
			body:     `{"user_id":"u1","self_role":"Carol","messages":[{"seq":1,"role":"Alice","content":"hi"},{"seq":2,"role":"Bob","content":"hey"}]}`,
			wantCode: "self_role_not_found",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, verr := ParseCreateInput([]byte(tc.body), fixedNow)
			if verr == nil {
				t.Fatalf("expected error code %q, got success", tc.wantCode)
			}
			if verr.Code != tc.wantCode {
				t.Fatalf("expected error code %q, got %q (%s)", tc.wantCode, verr.Code, verr.Message)
			}
		})
	}
}

func TestParseCreateInput_ValidStructuredBody(t *testing.T) {
	body := `{"user_id":"u1","conversation_id":"conv_1","messages":[{"seq":1,"role":"user","content":"hello"}]}`
	in, verr := ParseCreateInput([]byte(body), fixedNow)
	if verr != nil {
		t.Fatalf("unexpected error: %s", verr.Code)
	}
	if in.UserID != "u1" {
		t.Fatalf("unexpected user_id: %q", in.UserID)
	}
	if len(in.Messages) != 1 || in.Messages[0].Content != "hello" {
		t.Fatalf("unexpected messages: %+v", in.Messages)
	}
	if in.ConversationID == nil || *in.ConversationID != "conv_1" {
		t.Fatalf("unexpected conversation_id: %+v", in.ConversationID)
	}
}

func TestParseCreateInput_TextShorthand(t *testing.T) {
	in, verr := ParseCreateInput([]byte(`{"user_id":"u1","text":"pasted meeting notes"}`), fixedNow)
	if verr != nil {
		t.Fatalf("unexpected error: %s", verr.Code)
	}
	if len(in.Messages) != 1 {
		t.Fatalf("expected exactly one message, got %d", len(in.Messages))
	}
	m := in.Messages[0]
	if m.Seq != 1 || m.Role != "text" || m.Content != "pasted meeting notes" || m.OccurredAt != nil {
		t.Fatalf("unexpected synthetic message: %+v", m)
	}
}

func TestParseCreateInput_OccurredAtDefaultsToNow(t *testing.T) {
	in, verr := ParseCreateInput([]byte(`{"user_id":"u1","messages":[{"seq":1,"role":"user","content":"hi"}]}`), fixedNow)
	if verr != nil {
		t.Fatalf("unexpected error: %s", verr.Code)
	}
	if !in.OccurredAt.Equal(fixedNow) {
		t.Fatalf("expected occurred_at to default to injected now, got %v", in.OccurredAt)
	}
}

func TestParseCreateInput_MetadataDefaultsToEmptyObject(t *testing.T) {
	in, verr := ParseCreateInput([]byte(`{"user_id":"u1","messages":[{"seq":1,"role":"user","content":"hi"}]}`), fixedNow)
	if verr != nil {
		t.Fatalf("unexpected error: %s", verr.Code)
	}
	if string(in.Metadata) != "{}" {
		t.Fatalf("expected metadata to default to {}, got %s", in.Metadata)
	}
}

func TestParseCreateInput_SelfRole(t *testing.T) {
	t.Run("explicit self_role matching a message role is accepted", func(t *testing.T) {
		body := `{"user_id":"u1","self_role":"Alice","messages":[{"seq":1,"role":"Alice","content":"hi"},{"seq":2,"role":"Bob","content":"hey"}]}`
		in, verr := ParseCreateInput([]byte(body), fixedNow)
		if verr != nil {
			t.Fatalf("unexpected error: %s", verr.Code)
		}
		if in.SelfRole == nil || *in.SelfRole != "Alice" {
			t.Fatalf("unexpected self_role: %+v", in.SelfRole)
		}
	})

	t.Run("omitted on structured messages is stored as nil", func(t *testing.T) {
		in, verr := ParseCreateInput([]byte(`{"user_id":"u1","messages":[{"seq":1,"role":"user","content":"hi"}]}`), fixedNow)
		if verr != nil {
			t.Fatalf("unexpected error: %s", verr.Code)
		}
		if in.SelfRole != nil {
			t.Fatalf("expected nil self_role, got %+v", in.SelfRole)
		}
	})

	t.Run("omitted on text shorthand is stored as nil", func(t *testing.T) {
		in, verr := ParseCreateInput([]byte(`{"user_id":"u1","text":"pasted notes"}`), fixedNow)
		if verr != nil {
			t.Fatalf("unexpected error: %s", verr.Code)
		}
		if in.SelfRole != nil {
			t.Fatalf("expected nil self_role, got %+v", in.SelfRole)
		}
	})
}
