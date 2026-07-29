package llm

import (
	"context"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

func TestStub_ExtractUsesFixture(t *testing.T) {
	s := NewStub()
	want := []Fact{{Fact: "Moving to Berlin", Category: "projects", Slug: "berlin-move", OccurredAt: testNow}}
	s.Register("tr_1", want)

	got, err := s.Extract(context.Background(), Transcript{ID: "tr_1", OccurredAt: testNow}, nil)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(got) != 1 || got[0].Slug != "berlin-move" {
		t.Fatalf("expected registered fixture, got %+v", got)
	}
}

func TestStub_ExtractDefaultSkipsAssistantTurns(t *testing.T) {
	s := NewStub()
	tr := Transcript{
		ID:         "tr_unregistered",
		OccurredAt: testNow,
		Messages: []Message{
			{Role: "user", Content: "I'm moving to Berlin"},
			{Role: "assistant", Content: "Congrats! You should visit Kreuzberg."},
		},
	}

	got, err := s.Extract(context.Background(), tr, nil)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 fact (assistant turn skipped), got %d: %+v", len(got), got)
	}
	if got[0].Fact != "I'm moving to Berlin" {
		t.Errorf("unexpected fact text: %q", got[0].Fact)
	}
}

func TestStub_ExtractIsDeterministic(t *testing.T) {
	s := NewStub()
	tr := Transcript{ID: "tr_x", OccurredAt: testNow, Messages: []Message{{Role: "user", Content: "hello"}}}

	first, _ := s.Extract(context.Background(), tr, nil)
	second, _ := s.Extract(context.Background(), tr, nil)
	if len(first) != len(second) || first[0] != second[0] {
		t.Fatalf("stub must be deterministic: %+v vs %+v", first, second)
	}
}

func TestStub_MergeAppends(t *testing.T) {
	s := NewStub()
	body := FileBody("# Berlin move\n\n- Existing fact")
	facts := []Fact{{Fact: "New fact", TranscriptID: "tr_1", OccurredAt: testNow}}

	got, err := s.Merge(context.Background(), body, facts, nil)
	if err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if !strings.Contains(string(got), "- Existing fact") {
		t.Errorf("merge dropped the existing body: %q", got)
	}
	if !strings.Contains(string(got), "- New fact") {
		t.Errorf("merge did not append the new fact: %q", got)
	}
	// The stub must satisfy the same provenance constraint the merge prompt
	// puts on a real model, or the worker's no-loss validator rejects every
	// stub merge.
	if !strings.Contains(string(got), "^tr_1 @") {
		t.Errorf("merge did not attach a provenance marker: %q", got)
	}
}

func TestStub_ExtractAdditionalEdgeCases(t *testing.T) {
	t.Skip("TODO: cover the 200-char truncation boundary, whitespace-only messages, and an empty transcript if time permits")
}
