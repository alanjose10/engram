package llm

import "testing"

func TestNew_ProviderSelection(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{"stub", Config{Provider: "stub"}, false},
		{"empty defaults to stub", Config{}, false},
		{"anthropic with key", Config{Provider: "anthropic", APIKey: "sk-test"}, false},
		{"anthropic without key", Config{Provider: "anthropic"}, true},
		{"openai not implemented", Config{Provider: "openai"}, true},
		{"unknown provider", Config{Provider: "llama"}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := New(tc.cfg)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got provider %T", p)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if p == nil {
				t.Fatal("expected a provider, got nil")
			}
		})
	}
}

func TestAnthropic_RequestShape(t *testing.T) {
	t.Skip("TODO: assert the request omits sampling params and sets the extraction JSON schema, via an httptest server + option.WithBaseURL, once M4 finalizes the prompts")
}
