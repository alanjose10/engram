package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

// DefaultModel is used when LLM_MODEL is unset.
const DefaultModel = "claude-opus-4-8"

const (
	extractMaxTokens = 8000
	mergeMaxTokens   = 8000
)

// Anthropic is the real Provider, backed by the Claude API.
//
// Determinism note: PRD §3 asks for "temperature 0", but temperature (and
// top_p/top_k) were removed on current Claude models and now return a 400 —
// so this provider sets no sampling parameters at all. Output stability
// comes instead from a constrained JSON schema on extraction and from
// explicit prompt constraints, which is the current recommended approach.
type Anthropic struct {
	client anthropic.Client
	model  anthropic.Model
}

func NewAnthropic(apiKey, model string) *Anthropic {
	if model == "" {
		model = DefaultModel
	}
	var opts []option.RequestOption
	if apiKey != "" {
		opts = append(opts, option.WithAPIKey(apiKey))
	}
	return &Anthropic{
		client: anthropic.NewClient(opts...),
		model:  anthropic.Model(model),
	}
}

// extractionSchema constrains the extraction response so the result is
// always parseable, replacing the "JSON mode" the PRD calls for.
var extractionSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"required":             []string{"facts"},
	"properties": map[string]any{
		"facts": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"fact", "category", "slug", "occurred_at"},
				"properties": map[string]any{
					"fact":     map[string]any{"type": "string"},
					"category": map[string]any{"type": "string", "enum": []string{"profile", "preferences", "people", "projects", "knowledge", "events"}},
					"slug":     map[string]any{"type": "string"},
					// Date-only, matching the provenance marker format the
					// facts eventually render into (memtree §7).
					"occurred_at": map[string]any{"type": "string"},
				},
			},
		},
	},
}

func (a *Anthropic) Extract(ctx context.Context, t Transcript, listing TreeListing) ([]Fact, error) {
	prompt := buildExtractPrompt(t, listing)

	resp, err := a.client.Messages.New(ctx, anthropic.MessageNewParams{
		Model:     a.model,
		MaxTokens: extractMaxTokens,
		System: []anthropic.TextBlockParam{{
			Text: extractSystemPrompt,
		}},
		OutputConfig: anthropic.OutputConfigParam{
			Format: anthropic.JSONOutputFormatParam{Schema: extractionSchema},
		},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(prompt)),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("extract: %w", err)
	}

	raw := responseText(resp)
	if strings.TrimSpace(raw) == "" {
		return nil, fmt.Errorf("extract: empty response")
	}

	var parsed struct {
		Facts []struct {
			Fact       string `json:"fact"`
			Category   string `json:"category"`
			Slug       string `json:"slug"`
			OccurredAt string `json:"occurred_at"`
		} `json:"facts"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, fmt.Errorf("extract: parse response: %w", err)
	}

	facts := make([]Fact, 0, len(parsed.Facts))
	for _, f := range parsed.Facts {
		// The per-fact occurred_at is always the transcript's own time
		// (PRD §9) — the referenced event's timing lives in the fact text,
		// so the model's value is not trusted here.
		facts = append(facts, Fact{
			Fact:       f.Fact,
			Category:   f.Category,
			Slug:       f.Slug,
			OccurredAt: t.OccurredAt,
		})
	}
	return facts, nil
}

func (a *Anthropic) Merge(ctx context.Context, body FileBody, facts []Fact, listing TreeListing) (FileBody, error) {
	prompt := buildMergePrompt(body, facts, listing)

	resp, err := a.client.Messages.New(ctx, anthropic.MessageNewParams{
		Model:     a.model,
		MaxTokens: mergeMaxTokens,
		System: []anthropic.TextBlockParam{{
			Text: mergeSystemPrompt,
		}},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(prompt)),
		},
	})
	if err != nil {
		return "", fmt.Errorf("merge: %w", err)
	}

	merged := strings.TrimSpace(responseText(resp))
	if merged == "" {
		return "", fmt.Errorf("merge: empty response")
	}
	return FileBody(merged), nil
}

func responseText(resp *anthropic.Message) string {
	var b strings.Builder
	for _, block := range resp.Content {
		if text, ok := block.AsAny().(anthropic.TextBlock); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
}

func buildExtractPrompt(t Transcript, listing TreeListing) string {
	var b strings.Builder
	b.WriteString("EXISTING MEMORY FILES (reuse these exact slugs when a fact belongs to an\nentity that already has a file; create a new slug only if none fits):\n")
	b.WriteString(formatListing(listing))
	fmt.Fprintf(&b, "\n\nCONVERSATION (occurred %s):\n", t.OccurredAt.Format("2006-01-02"))
	for _, m := range t.Messages {
		fmt.Fprintf(&b, "%s: %s\n", m.Role, m.Content)
	}
	return b.String()
}

func buildMergePrompt(body FileBody, facts []Fact, listing TreeListing) string {
	var b strings.Builder
	b.WriteString("EXISTING MEMORY FILES (for cross-links only):\n")
	b.WriteString(formatListing(listing))
	b.WriteString("\n\nCURRENT FILE BODY:\n")
	b.WriteString(string(body))
	b.WriteString("\n\nNEW FACTS:\n")
	for _, f := range facts {
		fmt.Fprintf(&b, "- %s (%s)\n", f.Fact, f.OccurredAt.Format("2006-01-02"))
	}
	return b.String()
}

func formatListing(listing TreeListing) string {
	if len(listing) == 0 {
		return "(the tree is empty)"
	}
	return strings.Join(listing, "\n")
}
