package objectstore

import "testing"

func TestUserPath(t *testing.T) {
	tests := []struct {
		name   string
		userID string
		path   string
		want   string
	}{
		{"logical file path", "alice", "profile.md", "users/alice/profile.md"},
		{"empty path yields scoping prefix", "alice", "", "users/alice/"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := UserPath(tc.userID, tc.path); got != tc.want {
				t.Fatalf("UserPath(%q, %q) = %q, want %q", tc.userID, tc.path, got, tc.want)
			}
		})
	}
}
