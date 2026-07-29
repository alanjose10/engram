package worker

import (
	"testing"
	"time"

	"engram/internal/llm"
)

var testNow = time.Date(2026, 9, 15, 0, 0, 0, 0, time.UTC)

func fact(category, slug, text string) llm.Fact {
	return llm.Fact{Fact: text, Category: category, Slug: slug, TranscriptID: "tr_1", OccurredAt: testNow}
}

func TestRoute_MapsCategoriesToPaths(t *testing.T) {
	groups, warnings := Route([]llm.Fact{
		fact("profile", "ignored-slug", "Lives in Berlin"),
		fact("people", "willow", "Willow is a dog"),
		fact("projects", "berlin-move", "Moving in September"),
		fact("preferences", "communication", "Prefers short replies"),
		fact("knowledge", "golang", "Likes Go"),
	})
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %+v", warnings)
	}

	got := map[string]bool{}
	for _, g := range groups {
		got[g.Path] = true
	}
	for _, want := range []string{
		"profile.md", "people/willow.md", "projects/berlin-move.md",
		"preferences/communication.md", "knowledge/golang.md",
	} {
		if !got[want] {
			t.Errorf("expected a group for %s, got %v", want, got)
		}
	}
}

func TestRoute_GroupsFactsByFile(t *testing.T) {
	groups, _ := Route([]llm.Fact{
		fact("people", "willow", "Willow is a dog"),
		fact("people", "willow", "Willow is twelve"),
		fact("people", "anna", "Anna is a sister"),
	})
	if len(groups) != 2 {
		t.Fatalf("expected 2 groups, got %d: %+v", len(groups), groups)
	}
	if groups[0].Path != "people/willow.md" || len(groups[0].Facts) != 2 {
		t.Errorf("expected willow group with 2 facts first (first-seen order), got %+v", groups[0])
	}
}

func TestRoute_EventsSlugGetsDatePrefixWhenMissing(t *testing.T) {
	// The prompt asks for yyyy-mm-topic; a bare topic is repaired from the
	// fact's own occurred_at rather than rejected.
	groups, warnings := Route([]llm.Fact{fact("events", "berlin-relocation", "Moved to Berlin")})
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %+v", warnings)
	}
	if len(groups) != 1 || groups[0].Path != "events/2026-09-berlin-relocation.md" {
		t.Fatalf("expected a date-prefixed events path, got %+v", groups)
	}
}

func TestRoute_EventsSlugAlreadyPrefixedIsUnchanged(t *testing.T) {
	groups, _ := Route([]llm.Fact{fact("events", "2026-09-berlin-relocation", "Moved to Berlin")})
	if len(groups) != 1 || groups[0].Path != "events/2026-09-berlin-relocation.md" {
		t.Fatalf("expected the existing prefix preserved, got %+v", groups)
	}
}

func TestRoute_InvalidFactsBecomeWarningsNotDrops(t *testing.T) {
	groups, warnings := Route([]llm.Fact{
		fact("hobbies", "skiing", "Likes skiing"),  // invalid category
		fact("people", "Willow Smith", "Bad slug"), // invalid slug
		fact("people", "anna", "Anna is a sister"), // valid
	})
	if len(groups) != 1 {
		t.Fatalf("expected only the valid fact to route, got %+v", groups)
	}
	if len(warnings) != 2 {
		t.Fatalf("expected 2 warnings for the 2 rejected facts, got %+v", warnings)
	}
}

func TestRoute_AdditionalEdgeCases(t *testing.T) {
	t.Skip("TODO: cover an events slug that is date-prefixed but otherwise malformed, and a slug that only becomes over-long after the date prefix is added, if time permits")
}
