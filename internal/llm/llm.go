// Package llm defines the two LLM call sites the memory pipeline needs
// (PRD §3) and the providers that satisfy them: a deterministic stub for
// tests and keyless review, and a real Anthropic-backed implementation.
//
// The interfaces are deliberately narrow — extraction is judged on
// recall/precision and merging on edit quality, so each is independently
// testable and swappable (PRD §9).
package llm

import (
	"context"
	"time"
)

// Message is one turn of a transcript, stitched in seq order before being
// handed to the extractor.
type Message struct {
	Role    string
	Content string
}

// Transcript is the extraction input: the conversation plus the event
// time the pipeline reasons about (PRD §4 bitemporality — occurred_at,
// never ingested_at).
type Transcript struct {
	ID         string
	OccurredAt time.Time
	Messages   []Message

	// SelfName, when non-empty, is the exact Message.Role value that
	// represents the account owner in Messages (e.g. "Alice" in a
	// multi-party transcript). It exists so the model can be told who
	// "the user" refers to without forcing that speaker's role to the
	// literal string "user" — which would erase their name from every
	// fact written about them (M11, DECISIONS.md), the same problem M10
	// fixed for third parties. Left empty for the two conventions the
	// prompt's own vocabulary already recognizes without help: a normal
	// two-party "user"/"assistant" chat, and the {"text":...} shorthand.
	SelfName string
}

// TreeListing is the set of existing memory file paths, passed to both
// calls. Extraction gets paths only (never file contents) so it reuses
// existing slugs instead of fragmenting the tree; merging gets them to
// cross-link (PRD §9).
type TreeListing []string

// Fact is one extracted memory, pre-routing. Category and Slug are the
// LLM's proposal — the router (M5) validates them against the tree schema
// before anything is written.
//
// Distinct from memtree.Fact, which is the post-routing render input:
// this type carries the routing proposal, that one carries the resolved
// destination.
type Fact struct {
	Fact     string `json:"fact"`
	Category string `json:"category"`
	Slug     string `json:"slug"`

	// TranscriptID and OccurredAt are code-owned provenance, stamped from
	// the transcript after extraction rather than taken from the model —
	// the model has no reliable knowledge of either, and both are
	// load-bearing for the merge policy and the per-file ledger (PRD §8).
	TranscriptID string    `json:"transcript_id"`
	OccurredAt   time.Time `json:"occurred_at"`
}

// FileBody is a memory file's markdown body — no front-matter. The merge
// model never sees or writes front-matter; path/updated_at/
// source_transcripts are code-owned and reserialized around whatever the
// model returns (PRD §7, §8).
type FileBody string

// Extractor turns a transcript into durable memory facts (LLM call #1).
type Extractor interface {
	Extract(ctx context.Context, t Transcript, listing TreeListing) ([]Fact, error)
}

// Merger folds new facts into an existing memory file body (LLM call #2),
// returning the complete rewritten body.
type Merger interface {
	Merge(ctx context.Context, body FileBody, facts []Fact, listing TreeListing) (FileBody, error)
}

// Provider bundles both call sites, since every implementation supplies
// both and the worker needs them together.
type Provider interface {
	Extractor
	Merger
}
