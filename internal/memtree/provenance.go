package memtree

import (
	"regexp"
	"strings"
	"time"
)

// ProvenanceMark records which transcript a fact line came from and when
// it happened (PRD §7: "^transcript_id @occurred_at").
type ProvenanceMark struct {
	TranscriptID string
	OccurredAt   time.Time
}

const provenanceDateFormat = "2006-01-02"

// provenancePattern matches one marker, e.g. "^tr_01J9X @2026-07-14".
// The PRD's file-anatomy example only ever shows one marker per line,
// but the merge policy table (§9) requires a line to accumulate more
// than one over time ("MERGE: ... keep both provenance markers", "SKIP:
// ... append the new transcript id to that line's provenance") — so this
// parses zero or more trailing markers, not just one, resolving that
// ambiguity in the PRD.
var provenancePattern = regexp.MustCompile(`\^(\S+) @(\d{4}-\d{2}-\d{2})`)

// ParseLine splits a raw memory-file line into its fact text and
// trailing provenance markers. ok is false if the line has no markers at
// all (e.g. a markdown heading or a blank line).
func ParseLine(line string) (text string, marks []ProvenanceMark, ok bool) {
	matches := provenancePattern.FindAllStringSubmatchIndex(line, -1)
	if len(matches) == 0 {
		return line, nil, false
	}

	text = strings.TrimSpace(line[:matches[0][0]])
	for _, m := range matches {
		trID := line[m[2]:m[3]]
		date, err := time.Parse(provenanceDateFormat, line[m[4]:m[5]])
		if err != nil {
			continue // regex guarantees digit-shape, but not calendar validity (e.g. month 13)
		}
		marks = append(marks, ProvenanceMark{TranscriptID: trID, OccurredAt: date})
	}
	return text, marks, true
}

// StripLine returns just the fact text with provenance markers removed —
// the canonical, line-number-stable view cat and grep operate on by
// default (PRD §5).
func StripLine(line string) string {
	text, _, ok := ParseLine(line)
	if !ok {
		return line
	}
	return text
}

// StripBody removes provenance markers from every line of a file body.
// This stripped view is the canonical line-number space that cat and grep
// share (PRD §5) — both go through this function so a grep hit's
// line_number always addresses the same line the default cat view shows.
func StripBody(body string) string {
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		lines[i] = StripLine(line)
	}
	return strings.Join(lines, "\n")
}

// FormatMarks renders provenance marks back into their inline form, e.g.
// "^tr_01J9X @2026-07-14 ^tr_01JA2 @2026-07-18".
func FormatMarks(marks []ProvenanceMark) string {
	parts := make([]string, len(marks))
	for i, m := range marks {
		parts[i] = "^" + m.TranscriptID + " @" + m.OccurredAt.Format(provenanceDateFormat)
	}
	return strings.Join(parts, " ")
}
