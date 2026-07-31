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

func TestToLLMTranscript_KeepsEveryoneUnderTheirOwnNameWithExplicitSelfRole(t *testing.T) {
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

	// Nobody gets relabeled anymore (M11, DECISIONS.md) -- Alice keeps her
	// own name too, not just Bob (M10's fix). Facts about Alice would
	// otherwise come out as "User" instead of her actual name, the same
	// problem M10 fixed for third parties. SelfName carries which role is
	// self instead, so the prompt can annotate it.
	gotRoles := make([]string, len(out.Messages))
	for i, m := range out.Messages {
		gotRoles[i] = m.Role
	}
	wantRoles := []string{"Alice", "Bob", "Alice"}
	if len(gotRoles) != len(wantRoles) {
		t.Fatalf("got %d messages, want %d", len(gotRoles), len(wantRoles))
	}
	for i := range wantRoles {
		if gotRoles[i] != wantRoles[i] {
			t.Fatalf("message %d: got role %q, want %q", i, gotRoles[i], wantRoles[i])
		}
	}

	if out.SelfName != "Alice" {
		t.Fatalf("expected SelfName %q, got %q", "Alice", out.SelfName)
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
	// "user" already matches the prompt's own vocabulary, so no identity
	// annotation is needed -- this keeps the default two-party path's
	// prompt output byte-identical to before M11.
	if out.SelfName != "" {
		t.Fatalf("expected no SelfName for the default user/assistant convention, got %q", out.SelfName)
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
	// The synthetic "text" role isn't a name worth annotating -- it's
	// still relabeled to "user" directly, same as before M11.
	if out.SelfName != "" {
		t.Fatalf("expected no SelfName for the text shorthand, got %q", out.SelfName)
	}
}
