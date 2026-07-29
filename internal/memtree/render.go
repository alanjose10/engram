package memtree

import (
	"fmt"
	"strings"
	"time"
)

// Fact is one durable memory fact ready to be rendered into a fresh
// memory file.
type Fact struct {
	Text         string
	TranscriptID string
	OccurredAt   time.Time
}

// RenderFreshFile builds a brand-new memory file from a set of facts, no
// LLM involved — used when the Apply stage (PRD §8 step 5) hits a target
// file that doesn't exist yet. path must already be valid; RenderFreshFile
// fails closed on an invalid path rather than writing somewhere wrong.
func RenderFreshFile(path string, facts []Fact, now time.Time) (File, error) {
	if err := ValidatePath(path); err != nil {
		return File{}, err
	}
	if len(facts) == 0 {
		return File{}, fmt.Errorf("memtree: cannot render a fresh file with no facts")
	}

	var body strings.Builder
	body.WriteString(title(path))
	body.WriteString("\n\n")
	for _, f := range facts {
		mark := FormatMarks([]ProvenanceMark{{TranscriptID: f.TranscriptID, OccurredAt: f.OccurredAt}})
		fmt.Fprintf(&body, "- %s %s\n", f.Text, mark)
	}

	return File{
		Path:              path,
		UpdatedAt:         now,
		SourceTranscripts: sourceTranscripts(facts),
		Body:              strings.TrimRight(body.String(), "\n"),
	}, nil
}

// title derives a markdown H1 from a path's filename stem, e.g.
// "projects/berlin-move.md" -> "# Berlin move" (only the first word is
// capitalized, matching the PRD's own file-anatomy example).
// events/yyyy-mm-topic.md stems have their date prefix stripped first.
func title(path string) string {
	if path == ProfilePath {
		return "# Profile" // profile.md's slug is ignored (PRD §9); fixed title
	}

	segments := strings.Split(path, "/")
	stem := strings.TrimSuffix(segments[len(segments)-1], ".md")
	words := strings.Split(stem, "-")
	if len(words) >= 3 && len(words[0]) == 4 && isDigits(words[0]) && len(words[1]) == 2 && isDigits(words[1]) {
		words = words[2:]
	}
	if len(words) == 0 || words[0] == "" {
		return "# " + stem
	}
	words[0] = strings.ToUpper(words[0][:1]) + words[0][1:]
	return "# " + strings.Join(words, " ")
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// sourceTranscripts returns the deduplicated, first-seen-order list of
// transcript IDs across facts, for the front-matter ledger.
func sourceTranscripts(facts []Fact) []string {
	seen := make(map[string]bool, len(facts))
	out := make([]string, 0, len(facts))
	for _, f := range facts {
		if !seen[f.TranscriptID] {
			seen[f.TranscriptID] = true
			out = append(out, f.TranscriptID)
		}
	}
	return out
}
