package worker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"engram/internal/llm"
	"engram/internal/memtree"
	"engram/internal/objectstore"
)

// mergeAttempts is how many times a merge may fail code-side validation
// before the facts are parked under "## Unmerged" instead (PRD §8).
const mergeAttempts = 2

// applyFile writes one target file (PRD §8 step 5). It returns whether the
// file was actually written, plus any warnings worth surfacing on the job.
func (w *Worker) applyFile(ctx context.Context, userID string, group FileGroup, transcriptID string, listing llm.TreeListing) (written bool, warnings []llm.Warning, err error) {
	existing, found, err := w.readFile(ctx, userID, group.Path)
	if err != nil {
		return false, nil, err
	}

	// Per-file idempotency ledger: this transcript's facts are already
	// absorbed into this file, so replaying the job is a no-op costing zero
	// tokens (PRD §8 phase 2).
	if found && slices.Contains(existing.SourceTranscripts, transcriptID) {
		return false, nil, nil
	}

	now := w.now()
	var body memtree.File

	switch {
	case !found:
		// No LLM needed for a file that doesn't exist yet.
		body, err = memtree.RenderFreshFile(group.Path, toMemtreeFacts(group.Facts), now)
		if err != nil {
			return false, nil, fmt.Errorf("render fresh file: %w", err)
		}

	case strings.HasPrefix(group.Path, memtree.CategoryEvents+"/"):
		// events/ is append-only by policy, so appending in code enforces
		// that by construction rather than asking the model to respect it.
		existing.Body = appendFactLines(existing.Body, group.Facts)
		body = existing

	default:
		merged, mergeWarnings := w.mergeBody(ctx, existing, group, listing)
		warnings = append(warnings, mergeWarnings...)
		existing.Body = merged
		body = existing
	}

	// Front-matter is reserialized in code on every write — the model never
	// sees or sets it (PRD §7).
	body.Path = group.Path
	body.UpdatedAt = now
	if !slices.Contains(body.SourceTranscripts, transcriptID) {
		body.SourceTranscripts = append(body.SourceTranscripts, transcriptID)
	}

	if err := w.tree.Put(ctx, objectstore.UserPath(userID, group.Path), body.Bytes()); err != nil {
		return false, nil, err
	}
	return true, warnings, nil
}

// mergeBody runs the merge LLM, validating each attempt. If every attempt
// fails validation the facts are parked under "## Unmerged" with their
// provenance intact — degraded but lossless beats silent loss (PRD §8).
func (w *Worker) mergeBody(ctx context.Context, existing memtree.File, group FileGroup, listing llm.TreeListing) (string, []llm.Warning) {
	var warnings []llm.Warning

	for attempt := 1; attempt <= mergeAttempts; attempt++ {
		merged, err := w.provider.Merge(ctx, llm.FileBody(existing.Body), group.Facts, listing)
		if err != nil {
			warnings = append(warnings, llm.Warning{
				Reason: fmt.Sprintf("merge of %s failed on attempt %d: %v", group.Path, attempt, err),
			})
			continue
		}
		if err := ValidateMergedBody(existing.Body, string(merged)); err != nil {
			warnings = append(warnings, llm.Warning{
				Reason: fmt.Sprintf("merge of %s failed validation on attempt %d: %v", group.Path, attempt, err),
			})
			continue
		}
		return string(merged), warnings
	}

	warnings = append(warnings, llm.Warning{
		Reason: fmt.Sprintf("merge of %s failed %d times; facts parked under ## Unmerged", group.Path, mergeAttempts),
	})
	return appendUnmerged(existing.Body, group.Facts), warnings
}

func (w *Worker) readFile(ctx context.Context, userID, path string) (memtree.File, bool, error) {
	raw, err := w.tree.Get(ctx, objectstore.UserPath(userID, path))
	if errors.Is(err, objectstore.ErrNotFound) {
		return memtree.File{}, false, nil
	}
	if err != nil {
		return memtree.File{}, false, err
	}

	parsed, err := memtree.ParseFile(raw)
	if err != nil {
		return memtree.File{}, false, fmt.Errorf("parse %s: %w", path, err)
	}
	return parsed, true, nil
}

func appendFactLines(body string, facts []llm.Fact) string {
	var b strings.Builder
	b.WriteString(strings.TrimRight(body, "\n"))
	for _, f := range facts {
		fmt.Fprintf(&b, "\n- %s %s", f.Fact, provenanceFor(f))
	}
	return b.String()
}

// appendUnmerged parks facts the merge model could not incorporate, keeping
// their provenance so nothing becomes unattributable.
func appendUnmerged(body string, facts []llm.Fact) string {
	var b strings.Builder
	b.WriteString(strings.TrimRight(body, "\n"))
	if !strings.Contains(body, "## Unmerged") {
		b.WriteString("\n\n## Unmerged")
	}
	for _, f := range facts {
		fmt.Fprintf(&b, "\n- %s %s", f.Fact, provenanceFor(f))
	}
	return b.String()
}

func provenanceFor(f llm.Fact) string {
	return memtree.FormatMarks([]memtree.ProvenanceMark{{
		TranscriptID: f.TranscriptID,
		OccurredAt:   f.OccurredAt,
	}})
}

func toMemtreeFacts(facts []llm.Fact) []memtree.Fact {
	out := make([]memtree.Fact, 0, len(facts))
	for _, f := range facts {
		out = append(out, memtree.Fact{
			Text:         f.Fact,
			TranscriptID: f.TranscriptID,
			OccurredAt:   f.OccurredAt,
		})
	}
	return out
}
