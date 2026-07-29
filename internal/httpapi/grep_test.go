package httpapi

import "testing"

func TestBuildMatcher_SubstringDefault(t *testing.T) {
	match, err := buildMatcher("flat", false, false)
	if err != nil {
		t.Fatalf("unexpected error: %+v", err)
	}
	if !match("- Flat budget is a flat rate") {
		t.Error("expected a substring hit")
	}
	if match("- Nothing relevant here") {
		t.Error("unexpected hit")
	}
	// Substring mode must not treat the query as a pattern.
	if match2, _ := buildMatcher("f.at", false, false); match2("- Flat budget") {
		t.Error("substring mode wrongly interpreted the query as a regex")
	}
}

func TestBuildMatcher_IgnoreCase(t *testing.T) {
	match, _ := buildMatcher("BERLIN", false, true)
	if !match("- Moving to berlin in September") {
		t.Error("expected a case-insensitive hit")
	}
}

func TestBuildMatcher_Regex(t *testing.T) {
	match, err := buildMatcher(`budget.*month`, true, false)
	if err != nil {
		t.Fatalf("unexpected error: %+v", err)
	}
	if !match("- Flat budget EUR 1500/month") {
		t.Error("expected a regex hit")
	}
}

func TestBuildMatcher_RegexIgnoreCase(t *testing.T) {
	match, _ := buildMatcher(`^- moving`, true, true)
	if !match("- Moving to Berlin") {
		t.Error("expected case-insensitive regex to match")
	}
}

func TestBuildMatcher_InvalidRegexIsRejected(t *testing.T) {
	// An invalid pattern must fail up front as a 422, not per-file later.
	_, err := buildMatcher("[unclosed", true, false)
	if err == nil {
		t.Fatal("expected an error for an invalid regex")
	}
	if err.code != "invalid_regex" {
		t.Errorf("expected invalid_regex, got %q", err.code)
	}
}

func TestGrep_AdditionalEdgeCases(t *testing.T) {
	t.Skip("TODO: cover the 100-match truncation cap and path= subtree scoping against a seeded MinIO, once M7's testcontainers harness exists")
}
