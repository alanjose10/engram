package memtree

import "testing"

func TestValidatePath_HappyPath(t *testing.T) {
	valid := []string{
		"profile.md",
		"preferences/communication-style.md",
		"people/willow.md",
		"projects/berlin-move.md",
		"knowledge/likes-golang.md",
		"events/2026-09-berlin-relocation.md",
	}
	for _, p := range valid {
		if err := ValidatePath(p); err != nil {
			t.Errorf("ValidatePath(%q) = %v, want nil", p, err)
		}
	}
}

func TestValidatePath_Rejections(t *testing.T) {
	// These are the rules the milestone actually exists to enforce, so
	// each gets a real case rather than a TODO stub.
	tests := []struct {
		name string
		path string
	}{
		{"reserved grep", "grep"},
		{"reserved schema", "_schema.md"},
		{"unknown category", "hobbies/skiing.md"},
		{"depth exceeds cap", "people/willow/notes/extra.md"},
		{"bad slug chars", "people/Willow Smith.md"},
		{"events missing date prefix", "events/berlin-relocation.md"},
		{"not markdown", "people/willow.txt"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidatePath(tc.path); err == nil {
				t.Errorf("ValidatePath(%q) = nil, want error", tc.path)
			}
		})
	}
}

func TestCategory_HappyPath(t *testing.T) {
	tests := map[string]string{
		"profile.md":              CategoryProfile,
		"people/willow.md":        CategoryPeople,
		"events/2026-09-topic.md": CategoryEvents,
	}
	for path, want := range tests {
		got, ok := Category(path)
		if !ok || got != want {
			t.Errorf("Category(%q) = (%q, %v), want (%q, true)", path, got, ok, want)
		}
	}
}

func TestValidatePath_AdditionalEdgeCases(t *testing.T) {
	t.Skip("TODO: cover unicode slugs, uppercase category names, leading/trailing slashes, empty string, and the 60-char slug length boundary if time permits")
}
