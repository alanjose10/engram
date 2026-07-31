package llm

import (
	"context"
	"fmt"
	"strings"

	"engram/internal/memtree"
)

// Stub is a deterministic, keyless Provider. It powers the test pyramid
// and lets a reviewer run the whole pipeline with `LLM_PROVIDER=stub` and
// no API key (PRD §3).
//
// Lookup order for extraction: an exact fixture registered for the
// transcript ID, else a deterministic default derived from the user
// messages. The default exists so an unseeded end-to-end run still
// produces a real memory tree rather than an empty one — it is not
// pretending to be extraction quality, just deterministic plumbing.
type Stub struct {
	// Fixtures maps transcript ID to the facts Extract should return.
	Fixtures map[string][]Fact
}

func NewStub() *Stub {
	return &Stub{Fixtures: map[string][]Fact{}}
}

// Register pins a canned extraction result to a transcript ID.
func (s *Stub) Register(transcriptID string, facts []Fact) {
	if s.Fixtures == nil {
		s.Fixtures = map[string][]Fact{}
	}
	s.Fixtures[transcriptID] = facts
}

func (s *Stub) Extract(ctx context.Context, t Transcript, listing TreeListing) ([]Fact, error) {
	if facts, ok := s.Fixtures[t.ID]; ok {
		return facts, nil
	}

	var facts []Fact
	for _, m := range t.Messages {
		// Only the account owner's own turns: internal/worker.toLLMTranscript
		// relabels exactly one speaker to "user" (self_role, or the
		// "user"/"assistant" convention's default) and leaves everyone else
		// under their original role/name, so "not user" is the correct
		// exclusion test here — not the old "== assistant", which stopped
		// covering third-party human speakers once they stopped being
		// flattened to a literal "assistant" role (M10, DECISIONS.md). The
		// stub deliberately does not attempt the real prompt's "attribute a
		// third party's own fact to them by name" judgment call — that needs
		// real extraction quality, not deterministic plumbing.
		if m.Role != "user" {
			continue
		}
		text := strings.TrimSpace(m.Content)
		if text == "" {
			continue
		}
		if len(text) > 200 {
			text = text[:200]
		}
		facts = append(facts, Fact{
			Fact:         text,
			Category:     "knowledge",
			Slug:         "stub-notes",
			TranscriptID: t.ID,
			OccurredAt:   t.OccurredAt,
		})
	}
	return facts, nil
}

// Merge appends the new facts to the existing body, mirroring the APPEND
// row of the merge policy table (PRD §9). It deliberately implements only
// that row — MERGE/UPDATE/SKIP need real judgment, and having the stub
// fake them would make merge-behavior tests meaningless.
//
// It must emit provenance markers, exactly as the merge prompt requires of
// a real model ("Every line keeps its provenance markers"). Without them
// the worker's no-loss validator rejects every stub merge and parks the
// facts under "## Unmerged" — which would mean the keyless end-to-end path
// only ever exercises the failure branch.
func (s *Stub) Merge(ctx context.Context, body FileBody, facts []Fact, listing TreeListing) (FileBody, error) {
	var b strings.Builder
	b.WriteString(strings.TrimRight(string(body), "\n"))
	for _, f := range facts {
		mark := memtree.FormatMarks([]memtree.ProvenanceMark{{
			TranscriptID: f.TranscriptID,
			OccurredAt:   f.OccurredAt,
		}})
		fmt.Fprintf(&b, "\n- %s %s", f.Fact, mark)
	}
	b.WriteString("\n")
	return FileBody(b.String()), nil
}
