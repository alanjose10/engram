package llm

import (
	"fmt"
	"regexp"
)

// Code-side validation of extraction output (PRD §9). The prompt asks for
// well-formed facts; this enforces it, because the router writes these
// values into real file paths and a malformed slug would either escape the
// tree schema or fail deep in the apply stage.
//
// Rejected facts are never silently dropped — each one produces a Warning
// that the worker persists to jobs.warnings (PRD §8).
const (
	// MaxFacts caps one extraction's fact list (PRD §9).
	MaxFacts = 50

	// MaxFactChars is the length the prompt asks for; MaxFactCharsHard is
	// where rejection actually kicks in. The gap is deliberate tolerance
	// for a model that runs slightly long, not a second limit — facts
	// between the two are kept as-is without a warning (PRD §9).
	MaxFactChars     = 200
	MaxFactCharsHard = 300
)

// validCategories is the §9 category enum. It intentionally mirrors
// memtree's category constants rather than importing them: this is
// validating what the *model* proposed, before any path exists. memtree
// validates the resulting path separately, on the write path.
var validCategories = map[string]bool{
	"profile":     true,
	"preferences": true,
	"people":      true,
	"projects":    true,
	"knowledge":   true,
	"events":      true,
}

// slugPattern is the §9 slug rule.
var slugPattern = regexp.MustCompile(`^[a-z0-9-]{1,60}$`)

// Warning records a fact that failed validation, with enough context to
// debug the prompt later. Serialized into jobs.warnings.
type Warning struct {
	Fact   string `json:"fact"`
	Reason string `json:"reason"`
}

// ValidateFacts filters an extraction result down to the facts safe to
// route, returning a warning for every fact it drops.
func ValidateFacts(facts []Fact) (kept []Fact, warnings []Warning) {
	if len(facts) > MaxFacts {
		for _, f := range facts[MaxFacts:] {
			warnings = append(warnings, Warning{
				Fact:   f.Fact,
				Reason: fmt.Sprintf("extraction returned more than %d facts; this one was beyond the cap", MaxFacts),
			})
		}
		facts = facts[:MaxFacts]
	}

	for _, f := range facts {
		if reason := factRejectionReason(f); reason != "" {
			warnings = append(warnings, Warning{Fact: f.Fact, Reason: reason})
			continue
		}
		kept = append(kept, f)
	}
	return kept, warnings
}

func factRejectionReason(f Fact) string {
	if f.Fact == "" {
		return "fact text is empty"
	}
	if len(f.Fact) > MaxFactCharsHard {
		return fmt.Sprintf("fact text is %d chars, over the %d-char hard limit", len(f.Fact), MaxFactCharsHard)
	}
	if !validCategories[f.Category] {
		return fmt.Sprintf("category %q is not one of the six valid categories", f.Category)
	}
	// profile is a single fixed file, so its slug is ignored rather than
	// validated (PRD §9) — the router maps the category straight to
	// profile.md.
	if f.Category != "profile" && !slugPattern.MatchString(f.Slug) {
		return fmt.Sprintf("slug %q does not match ^[a-z0-9-]{1,60}$", f.Slug)
	}
	return ""
}
