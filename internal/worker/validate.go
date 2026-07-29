package worker

import (
	"fmt"
	"strings"

	"engram/internal/memtree"
)

// ValidateMergedBody enforces, in code, the invariants the merge prompt
// only *asks* for (PRD §8 step 5). The model is instructed to supersede
// rather than delete; this is the checkable version of that promise, and
// it is the reason a bad merge degrades into "## Unmerged" instead of
// silently losing history.
//
// Two properties:
//  1. No-loss: each provenance marker appears in the new body at least as
//     many times as in the old one.
//  2. Every fact line in the new body carries provenance.
//
// The no-loss check counts occurrences rather than testing set membership,
// which PRD §8's wording ("every marker present in the old body appears in
// the new body") would literally allow. Set membership is too weak to be
// worth much: a file normally holds several facts from the same
// transcript, so they share an identical marker, and deleting one of them
// leaves the marker still "present" via its siblings. Counting catches
// that. It stays correct against the §9 policy table because every rule
// there maps one new fact onto one existing line — no rule consolidates
// two existing lines into one — so a legitimate merge never reduces a
// marker's count.
func ValidateMergedBody(oldBody, newBody string) error {
	newCounts := markerCounts(newBody)

	for marker, oldCount := range markerCounts(oldBody) {
		if newCounts[marker] < oldCount {
			return fmt.Errorf(
				"merge dropped provenance marker %q (%d occurrences before, %d after) — supersede, never delete",
				marker, oldCount, newCounts[marker])
		}
	}

	for i, line := range strings.Split(newBody, "\n") {
		if !isFactLine(line) {
			continue
		}
		if _, marks, ok := memtree.ParseLine(line); !ok || len(marks) == 0 {
			return fmt.Errorf("line %d is a fact line with no provenance marker: %q", i+1, line)
		}
	}

	return nil
}

// markerCounts tallies how many times each "transcriptID@date" marker
// appears across a body.
func markerCounts(body string) map[string]int {
	counts := map[string]int{}
	for line := range strings.SplitSeq(body, "\n") {
		_, marks, ok := memtree.ParseLine(line)
		if !ok {
			continue
		}
		for _, m := range marks {
			counts[m.TranscriptID+"@"+m.OccurredAt.Format("2006-01-02")]++
		}
	}
	return counts
}

// isFactLine reports whether a line is a bullet carrying a fact, as
// opposed to a heading, blank line, or prose.
func isFactLine(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(line), "- ")
}
