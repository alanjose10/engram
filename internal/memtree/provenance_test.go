package memtree

import (
	"testing"
	"time"
)

func TestParseLine_SingleMarker(t *testing.T) {
	line := "- Moving to Berlin in September 2026 for a job at Acme ^tr_01J9X @2026-07-14"
	text, marks, ok := ParseLine(line)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if text != "- Moving to Berlin in September 2026 for a job at Acme" {
		t.Errorf("text = %q", text)
	}
	if len(marks) != 1 || marks[0].TranscriptID != "tr_01J9X" {
		t.Fatalf("marks = %+v", marks)
	}
	want := time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)
	if !marks[0].OccurredAt.Equal(want) {
		t.Errorf("OccurredAt = %v, want %v", marks[0].OccurredAt, want)
	}
}

func TestParseLine_MultipleMarkers(t *testing.T) {
	// The file-anatomy example (PRD §7) only shows one marker per line,
	// but the merge policy (§9) requires lines to accumulate more than
	// one over time (MERGE keeps both markers; SKIP appends a new one) —
	// this is the case that resolves that ambiguity, so it's worth a
	// real test rather than a TODO stub.
	line := "- Flat budget agreed ^tr_01J9X @2026-07-14 ^tr_01JA2 @2026-07-18"
	text, marks, ok := ParseLine(line)
	if !ok {
		t.Fatal("expected ok=true")
	}
	if text != "- Flat budget agreed" {
		t.Errorf("text = %q", text)
	}
	if len(marks) != 2 {
		t.Fatalf("expected 2 marks, got %d: %+v", len(marks), marks)
	}
}

func TestStripLine(t *testing.T) {
	line := "- Flat budget agreed ^tr_01J9X @2026-07-14"
	if got := StripLine(line); got != "- Flat budget agreed" {
		t.Errorf("StripLine = %q", got)
	}
}

func TestFormatMarks_RoundTrip(t *testing.T) {
	marks := []ProvenanceMark{
		{TranscriptID: "tr_01J9X", OccurredAt: time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)},
		{TranscriptID: "tr_01JA2", OccurredAt: time.Date(2026, 7, 18, 0, 0, 0, 0, time.UTC)},
	}
	_, parsed, ok := ParseLine("- fact " + FormatMarks(marks))
	if !ok || len(parsed) != 2 {
		t.Fatalf("round-trip failed: parsed=%+v ok=%v", parsed, ok)
	}
}

func TestParseLine_AdditionalEdgeCases(t *testing.T) {
	t.Skip("TODO: cover lines with no markers (headings/blank lines), malformed calendar dates (e.g. month 13), and markers embedded mid-sentence if time permits")
}
