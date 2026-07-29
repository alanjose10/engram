package worker

import "testing"

const oldBody = `# Berlin move

- Moving to Berlin in September 2026 ^tr_01J9X @2026-07-14
- Flat budget EUR 1500/month ^tr_01J9X @2026-07-14`

func TestValidateMergedBody_AcceptsSupersede(t *testing.T) {
	// The UPDATE case: a newer fact wins, but the superseded value is folded
	// in and both provenance markers survive.
	newBody := `# Berlin move

- Moving to Berlin in September 2026 ^tr_01J9X @2026-07-14
- Flat budget EUR 1800/month (previously EUR 1500) ^tr_01J9X @2026-07-14 ^tr_01JA2 @2026-07-18`

	if err := ValidateMergedBody(oldBody, newBody); err != nil {
		t.Fatalf("expected a superseding merge to pass: %v", err)
	}
}

func TestValidateMergedBody_RejectsDroppedProvenance(t *testing.T) {
	// A merge that deletes a line instead of superseding it loses that
	// line's provenance — this is the invariant that makes
	// "supersede, never delete" mechanically checkable.
	newBody := `# Berlin move

- Moving to Berlin in September 2026 ^tr_01J9X @2026-07-14`

	err := ValidateMergedBody(oldBody, newBody)
	if err == nil {
		t.Fatal("expected an error when a provenance marker disappears")
	}
}

func TestValidateMergedBody_RejectsFactLineWithoutProvenance(t *testing.T) {
	newBody := oldBody + "\n- A brand new fact with no marker"

	if err := ValidateMergedBody(oldBody, newBody); err == nil {
		t.Fatal("expected an error for a fact line with no provenance marker")
	}
}

func TestValidateMergedBody_IgnoresNonFactLines(t *testing.T) {
	// Headings and blank lines legitimately carry no provenance.
	newBody := oldBody + "\n\n## History\n\nSome prose about the move."

	if err := ValidateMergedBody(oldBody, newBody); err != nil {
		t.Fatalf("headings and prose should not require provenance: %v", err)
	}
}

func TestValidateMergedBody_AdditionalEdgeCases(t *testing.T) {
	t.Skip("TODO: cover a merge that reorders lines, one that rewrites a marker's date, and an empty new body, if time permits")
}
