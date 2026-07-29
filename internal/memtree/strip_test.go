package memtree

import (
	"strings"
	"testing"
)

// The stripped view is the canonical line-number space shared by cat and
// grep (PRD §5), so the property that actually matters is that stripping
// preserves line count and position — otherwise a grep hit's line_number
// would address a different line than cat shows.
func TestStripBody_PreservesLineNumbering(t *testing.T) {
	body := `# Berlin move

- Moving to Berlin ^tr_01J9X @2026-07-14
- Flat budget EUR 1500 ^tr_01J9X @2026-07-14 ^tr_01JA2 @2026-07-18

## History
- Old value ^tr_01J9X @2026-07-14`

	stripped := StripBody(body)

	original := strings.Split(body, "\n")
	got := strings.Split(stripped, "\n")
	if len(got) != len(original) {
		t.Fatalf("line count changed: %d -> %d", len(original), len(got))
	}
	if strings.Contains(stripped, "^tr_") {
		t.Errorf("provenance markers survived stripping:\n%s", stripped)
	}
	if got[0] != "# Berlin move" || got[1] != "" {
		t.Errorf("non-fact lines were altered: %q, %q", got[0], got[1])
	}
	if got[2] != "- Moving to Berlin" {
		t.Errorf("unexpected stripped fact line: %q", got[2])
	}
	if got[3] != "- Flat budget EUR 1500" {
		t.Errorf("multi-marker line stripped incorrectly: %q", got[3])
	}
}

func TestStripBody_AdditionalEdgeCases(t *testing.T) {
	t.Skip("TODO: cover an empty body, a body with trailing newlines, and CRLF line endings if time permits")
}
