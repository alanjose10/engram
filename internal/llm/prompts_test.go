package llm

import (
	"strings"
	"testing"
)

func TestBuildExtractionPrompt_InterpolatesEverything(t *testing.T) {
	tr := Transcript{
		ID:         "tr_01J9X",
		OccurredAt: testNow,
		Messages: []Message{
			{Role: "user", Content: "I'm moving to Berlin next month"},
			{Role: "assistant", Content: "Congrats!"},
		},
	}
	got := buildExtractionPrompt(tr, TreeListing{"people/willow.md", "projects/berlin-move.md"})

	// No placeholder may survive rendering — a leftover {tree_listing}
	// would silently ship the literal token to the model.
	for _, placeholder := range []string{"{occurred_at}", "{tree_listing}", "{transcript}"} {
		if strings.Contains(got, placeholder) {
			t.Errorf("placeholder %s was not interpolated", placeholder)
		}
	}
	for _, want := range []string{"2026-07-29", "people/willow.md", "moving to Berlin next month", "THE BAR:"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
}

func TestBuildMergePrompt_InterpolatesEverything(t *testing.T) {
	facts := []Fact{{
		Fact:         "Flat budget EUR 1500/month",
		Category:     "projects",
		Slug:         "berlin-move",
		TranscriptID: "tr_01JA2",
		OccurredAt:   testNow,
	}}
	got := buildMergePrompt("# Berlin move\n\n- Existing fact", facts, TreeListing{"people/willow.md"})

	for _, placeholder := range []string{"{tree_listing}", "{file_body}", "{id}", "{date}", "{facts_json}"} {
		if strings.Contains(got, placeholder) {
			t.Errorf("placeholder %s was not interpolated", placeholder)
		}
	}
	for _, want := range []string{"tr_01JA2", "2026-07-29", "- Existing fact", "Flat budget", "APPEND", "SKIP"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
}

func TestBuildMergePrompt_EmptyListing(t *testing.T) {
	got := buildMergePrompt("body", nil, nil)
	if strings.Contains(got, "{tree_listing}") {
		t.Error("empty listing left the placeholder unrendered")
	}
	if !strings.Contains(got, "(the tree is empty)") {
		t.Error("expected an explicit empty-tree marker rather than a blank gap")
	}
}

func TestPrompts_AdditionalEdgeCases(t *testing.T) {
	t.Skip("TODO: golden-file the fully rendered prompts so §9 wording drift shows up as a diff, once the §10 eval fixtures land")
}
