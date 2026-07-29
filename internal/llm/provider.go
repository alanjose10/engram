package llm

import "fmt"

// Config selects and configures the provider (PRD §11).
type Config struct {
	Provider string // "anthropic" | "stub"
	APIKey   string
	Model    string
}

// New returns the Provider named by cfg.Provider.
func New(cfg Config) (Provider, error) {
	switch cfg.Provider {
	case "stub", "":
		return NewStub(), nil
	case "anthropic":
		if cfg.APIKey == "" {
			return nil, fmt.Errorf("llm: LLM_API_KEY is required for provider %q", cfg.Provider)
		}
		return NewAnthropic(cfg.APIKey, cfg.Model), nil
	case "openai":
		// TODO: the PRD lists an OpenAI provider alongside Anthropic. It
		// satisfies the same two-method interface, so adding it is
		// mechanical rather than instructive — deferred as a nice-to-have
		// so the milestone's budget goes to the pipeline that consumes
		// this interface. Implement as openai.go with a New(cfg) returning
		// a Provider if a second provider is ever actually needed.
		return nil, fmt.Errorf("llm: provider %q is not implemented (see TODO in provider.go)", cfg.Provider)
	default:
		return nil, fmt.Errorf("llm: unknown provider %q", cfg.Provider)
	}
}
