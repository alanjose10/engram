package worker

import (
	"testing"

	"engram/internal/transcripts"
)

func rolesOf(t []transcripts.Message) []string {
	out := make([]string, len(t))
	for i, m := range t {
		out[i] = m.Role
	}
	return out
}

func TestToLLMTranscript_RelabelsSelfOnlyKeepsThirdPartyNames(t *testing.T) {
	original := []transcripts.Message{
		{Seq: 1, Role: "Alice", Content: "I'm moving to Berlin"},
		{Seq: 2, Role: "Bob", Content: "Nice, when?"},
		{Seq: 3, Role: "Alice", Content: "September"},
	}
	selfRole := "Alice"
	detail := transcripts.TranscriptDetail{
		Transcript: transcripts.Transcript{ID: "tr_1", SelfRole: &selfRole, OccurredAt: testNow},
	}

	out := toLLMTranscript(detail, original)

	gotRoles := make([]string, len(out.Messages))
	for i, m := range out.Messages {
		gotRoles[i] = m.Role
	}
	// Only Alice (self_role) normalizes to "user" -- Bob keeps his own name
	// rather than being flattened to "assistant" (M10, DECISIONS.md): most
	// real transcripts are between actual people, and collapsing every
	// third party into "assistant" made it impossible to attribute a fact
	// about them by name.
	wantRoles := []string{"user", "Bob", "user"}
	if len(gotRoles) != len(wantRoles) {
		t.Fatalf("got %d messages, want %d", len(gotRoles), len(wantRoles))
	}
	for i := range wantRoles {
		if gotRoles[i] != wantRoles[i] {
			t.Fatalf("message %d: got role %q, want %q", i, gotRoles[i], wantRoles[i])
		}
	}

	// The persisted, original roles must be untouched by relabeling —
	// toLLMTranscript only reads from original, never mutates it.
	if got := rolesOf(original); got[0] != "Alice" || got[1] != "Bob" || got[2] != "Alice" {
		t.Fatalf("original messages were mutated: %+v", got)
	}
}

func TestToLLMTranscript_DefaultsSelfRoleToUserForStructuredMessages(t *testing.T) {
	original := []transcripts.Message{
		{Seq: 1, Role: "user", Content: "hi"},
		{Seq: 2, Role: "assistant", Content: "hello"},
	}
	detail := transcripts.TranscriptDetail{
		Transcript: transcripts.Transcript{ID: "tr_1", SelfRole: nil, OccurredAt: testNow},
	}

	out := toLLMTranscript(detail, original)
	if out.Messages[0].Role != "user" || out.Messages[1].Role != "assistant" {
		t.Fatalf("unexpected roles: %+v", out.Messages)
	}
}

func TestToLLMTranscript_DefaultsSelfRoleToTextForShorthand(t *testing.T) {
	original := []transcripts.Message{
		{Seq: 1, Role: "text", Content: "pasted meeting notes"},
	}
	detail := transcripts.TranscriptDetail{
		Transcript: transcripts.Transcript{ID: "tr_1", SelfRole: nil, OccurredAt: testNow},
	}

	out := toLLMTranscript(detail, original)
	if len(out.Messages) != 1 || out.Messages[0].Role != "user" {
		t.Fatalf("expected the lone text message to relabel to user, got %+v", out.Messages)
	}
}
