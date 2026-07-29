package memtree

import (
	"testing"
	"time"
)

func TestParseFile_RoundTrip(t *testing.T) {
	original := File{
		Path:              "projects/berlin-move.md",
		UpdatedAt:         time.Date(2026, 7, 15, 10, 4, 22, 0, time.UTC),
		SourceTranscripts: []string{"tr_01J9X", "tr_01JA2"},
		Body:              "# Berlin move\n\n- Moving to Berlin in September 2026 for a job at Acme ^tr_01J9X @2026-07-14",
	}

	parsed, err := ParseFile(original.Bytes())
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	if parsed.Path != original.Path {
		t.Errorf("Path = %q, want %q", parsed.Path, original.Path)
	}
	if !parsed.UpdatedAt.Equal(original.UpdatedAt) {
		t.Errorf("UpdatedAt = %v, want %v", parsed.UpdatedAt, original.UpdatedAt)
	}
	if parsed.Body != original.Body {
		t.Errorf("Body = %q, want %q", parsed.Body, original.Body)
	}
	if len(parsed.SourceTranscripts) != 2 || parsed.SourceTranscripts[0] != "tr_01J9X" || parsed.SourceTranscripts[1] != "tr_01JA2" {
		t.Errorf("SourceTranscripts = %v, want [tr_01J9X tr_01JA2]", parsed.SourceTranscripts)
	}
}

func TestParseFile_MissingFrontMatter(t *testing.T) {
	if _, err := ParseFile([]byte("# just a body, no front-matter\n")); err == nil {
		t.Fatal("expected an error for missing front-matter")
	}
}

func TestParseFile_AdditionalEdgeCases(t *testing.T) {
	t.Skip("TODO: cover empty source_transcripts list, malformed updated_at, missing closing delimiter, and CRLF line endings if time permits")
}
