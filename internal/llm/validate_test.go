package llm

import (
	"strings"
	"testing"
)

func validFact() Fact {
	return Fact{Fact: "Moving to Berlin in September 2026", Category: "projects", Slug: "berlin-move", OccurredAt: testNow}
}

func TestValidateFacts_KeepsValid(t *testing.T) {
	kept, warnings := ValidateFacts([]Fact{validFact()})
	if len(kept) != 1 {
		t.Fatalf("expected the valid fact to be kept, got %d", len(kept))
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %+v", warnings)
	}
}

func TestValidateFacts_Rejections(t *testing.T) {
	tests := []struct {
		name       string
		mutate     func(*Fact)
		wantReason string
	}{
		{"empty fact text", func(f *Fact) { f.Fact = "" }, "empty"},
		{"invalid category", func(f *Fact) { f.Category = "hobbies" }, "category"},
		{"uppercase slug", func(f *Fact) { f.Slug = "BerlinMove" }, "slug"},
		{"slug with spaces", func(f *Fact) { f.Slug = "berlin move" }, "slug"},
		{"empty slug", func(f *Fact) { f.Slug = "" }, "slug"},
		{"fact over hard limit", func(f *Fact) { f.Fact = strings.Repeat("x", MaxFactCharsHard+1) }, "hard limit"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := validFact()
			tc.mutate(&f)

			kept, warnings := ValidateFacts([]Fact{f})
			if len(kept) != 0 {
				t.Fatalf("expected the fact to be rejected, got %+v", kept)
			}
			if len(warnings) != 1 {
				t.Fatalf("expected exactly one warning, got %+v", warnings)
			}
			if !strings.Contains(warnings[0].Reason, tc.wantReason) {
				t.Errorf("warning reason %q does not mention %q", warnings[0].Reason, tc.wantReason)
			}
		})
	}
}

func TestValidateFacts_ProfileSlugIgnored(t *testing.T) {
	// profile is a single fixed file, so its slug is ignored rather than
	// validated (PRD §9).
	f := validFact()
	f.Category = "profile"
	f.Slug = "ANYTHING GOES"

	kept, warnings := ValidateFacts([]Fact{f})
	if len(kept) != 1 {
		t.Fatalf("expected profile fact to be kept despite its slug, warnings: %+v", warnings)
	}
}

func TestValidateFacts_ToleranceBandKeptSilently(t *testing.T) {
	// Between the soft (200) and hard (300) cap the fact is kept as-is and
	// produces no warning — the gap is tolerance, not a second limit.
	f := validFact()
	f.Fact = strings.Repeat("x", MaxFactChars+50)

	kept, warnings := ValidateFacts([]Fact{f})
	if len(kept) != 1 {
		t.Fatalf("expected fact within the tolerance band to be kept")
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warning inside the tolerance band, got %+v", warnings)
	}
}

func TestValidateFacts_CapsListLength(t *testing.T) {
	facts := make([]Fact, MaxFacts+3)
	for i := range facts {
		facts[i] = validFact()
	}

	kept, warnings := ValidateFacts(facts)
	if len(kept) != MaxFacts {
		t.Fatalf("expected %d facts kept, got %d", MaxFacts, len(kept))
	}
	if len(warnings) != 3 {
		t.Fatalf("expected 3 over-cap warnings, got %d: %+v", len(warnings), warnings)
	}
}

func TestValidateFacts_AdditionalEdgeCases(t *testing.T) {
	t.Skip("TODO: cover the exact 60-char slug boundary, multibyte fact text vs the byte-based length cap, and a nil fact list if time permits")
}
