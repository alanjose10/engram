package memtree

import (
	"strings"
	"testing"
	"time"
)

func TestRenderFreshFile_HappyPath(t *testing.T) {
	occurredAt := time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)
	facts := []Fact{
		{Text: "Moving to Berlin in September 2026 for a job at Acme", TranscriptID: "tr_01J9X", OccurredAt: occurredAt},
		{Text: "Flat budget €1,500/month", TranscriptID: "tr_01J9X", OccurredAt: occurredAt},
	}
	now := time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC)

	f, err := RenderFreshFile("projects/berlin-move.md", facts, now)
	if err != nil {
		t.Fatalf("RenderFreshFile: %v", err)
	}
	if !strings.HasPrefix(f.Body, "# Berlin move") {
		t.Errorf("expected title prefix, got body: %q", f.Body)
	}
	if len(f.SourceTranscripts) != 1 || f.SourceTranscripts[0] != "tr_01J9X" {
		t.Errorf("SourceTranscripts = %v, want [tr_01J9X]", f.SourceTranscripts)
	}
	if !strings.Contains(f.Body, "^tr_01J9X @2026-07-14") {
		t.Errorf("expected provenance marker in body: %q", f.Body)
	}
	if !f.UpdatedAt.Equal(now) {
		t.Errorf("UpdatedAt = %v, want %v", f.UpdatedAt, now)
	}
}

func TestRenderFreshFile_InvalidPath(t *testing.T) {
	_, err := RenderFreshFile("hobbies/skiing.md", []Fact{{Text: "x", TranscriptID: "tr_1", OccurredAt: time.Now()}}, time.Now())
	if err == nil {
		t.Fatal("expected an error for an invalid category")
	}
}

func TestRenderFreshFile_AdditionalEdgeCases(t *testing.T) {
	t.Skip("TODO: cover profile.md's fixed title, events/ title derivation stripping the date prefix, and an empty facts list if time permits")
}
