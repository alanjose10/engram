package worker

import (
	"fmt"
	"regexp"

	"engram/internal/llm"
	"engram/internal/memtree"
)

// FileGroup is a set of facts destined for one memory file.
type FileGroup struct {
	Path  string
	Facts []llm.Fact
}

// eventDatePrefix matches the yyyy-mm- prefix the events category requires.
var eventDatePrefix = regexp.MustCompile(`^\d{4}-\d{2}-`)

// Route turns validated facts into per-file groups (PRD §8 step 4). It is
// pure code — no LLM — so the mapping from a fact's proposed category and
// slug to an actual object path is deterministic and testable.
//
// Facts that fail validation, or whose path is illegal even after repair,
// become warnings rather than being dropped silently.
func Route(facts []llm.Fact) ([]FileGroup, []llm.Warning) {
	kept, warnings := llm.ValidateFacts(facts)

	var groups []FileGroup
	index := map[string]int{} // path -> position in groups, preserving first-seen order

	for _, f := range kept {
		path, err := pathFor(f)
		if err != nil {
			warnings = append(warnings, llm.Warning{Fact: f.Fact, Reason: err.Error()})
			continue
		}
		if i, ok := index[path]; ok {
			groups[i].Facts = append(groups[i].Facts, f)
			continue
		}
		index[path] = len(groups)
		groups = append(groups, FileGroup{Path: path, Facts: []llm.Fact{f}})
	}

	return groups, warnings
}

func pathFor(f llm.Fact) (string, error) {
	var path string
	switch f.Category {
	case memtree.CategoryProfile:
		// profile is a single fixed file; the slug is ignored (PRD §9).
		path = memtree.ProfilePath
	case memtree.CategoryEvents:
		path = fmt.Sprintf("events/%s.md", eventSlug(f))
	default:
		path = fmt.Sprintf("%s/%s.md", f.Category, f.Slug)
	}

	if err := memtree.ValidatePath(path); err != nil {
		return "", fmt.Errorf("routed path is invalid: %w", err)
	}
	return path, nil
}

// eventSlug repairs an events slug that is missing the yyyy-mm- prefix the
// schema requires. The prompt asks for "yyyy-mm-topic", but a model that
// returns a bare topic would otherwise have a perfectly good fact rejected
// on a formatting technicality — and the correct prefix is already known
// from the fact's own occurred_at. This is a deterministic repair using
// data the pipeline already holds, not invented content.
func eventSlug(f llm.Fact) string {
	if eventDatePrefix.MatchString(f.Slug) {
		return f.Slug
	}
	return f.OccurredAt.Format("2006-01") + "-" + f.Slug
}
