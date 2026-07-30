package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"engram/internal/llm"
	"engram/internal/objectstore"
	"engram/internal/transcripts"
)

// DefaultPollInterval is how often an idle worker looks for new jobs.
const DefaultPollInterval = 2 * time.Second

// TreeStore is the object-store surface the pipeline needs. It exists as
// an interface (satisfied by *objectstore.Tree) so the integration suite
// can wrap it with fault injection — the crash-replay test makes Put fail
// partway through a job deterministically, no process-killing required
// (PRD §10).
type TreeStore interface {
	List(ctx context.Context) ([]string, error)
	Get(ctx context.Context, path string) ([]byte, error)
	Put(ctx context.Context, path string, data []byte) error
}

type Worker struct {
	queue       *Queue
	transcripts *transcripts.Store
	tree        TreeStore
	provider    llm.Provider
	logger      *slog.Logger

	pollInterval time.Duration
	// now is injectable so tests get deterministic updated_at values.
	now func() time.Time
}

func New(queue *Queue, store *transcripts.Store, tree TreeStore, provider llm.Provider, logger *slog.Logger) *Worker {
	return &Worker{
		queue:        queue,
		transcripts:  store,
		tree:         tree,
		provider:     provider,
		logger:       logger,
		pollInterval: DefaultPollInterval,
		now:          func() time.Time { return time.Now().UTC() },
	}
}

// Run processes jobs until ctx is cancelled.
//
// Serial by design: one job at a time means concurrent read-modify-write on
// a memory file cannot happen, which is why no compare-and-swap is needed
// on the object store (PRD §2). TODO: WORKER_CONCURRENCY > 1 needs
// conditional PUTs (If-Match / If-None-Match) before it is safe.
func (w *Worker) Run(ctx context.Context) error {
	w.logger.Info("worker started", "poll_interval", w.pollInterval)

	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		// Drain everything currently due before going back to sleep.
		for {
			if err := ctx.Err(); err != nil {
				return nil
			}
			done, err := w.processNext(ctx)
			if err != nil {
				w.logger.Error("job processing error", "error", err)
			}
			if !done {
				break
			}
		}

		select {
		case <-ctx.Done():
			w.logger.Info("worker stopping")
			return nil
		case <-ticker.C:
		}
	}
}

// ProcessOne claims and runs at most one job, reporting whether one was
// claimed. Exported for the integration suite, which needs to step the
// pipeline one job at a time (crash-replay, backoff assertions) rather
// than race against the polling loop.
func (w *Worker) ProcessOne(ctx context.Context) (bool, error) {
	return w.processNext(ctx)
}

// processNext claims and runs one job. It reports whether a job was
// claimed, so the caller can keep draining.
func (w *Worker) processNext(ctx context.Context) (bool, error) {
	job, err := w.queue.Claim(ctx)
	if errors.Is(err, ErrNoJobs) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	logger := w.logger.With("job_id", job.ID, "transcript_id", job.TranscriptID, "attempt", job.Attempts)
	logger.Info("job claimed")

	if err := w.process(ctx, job, logger); err != nil {
		logger.Error("job failed", "error", err)
		if rescheduleErr := w.queue.Reschedule(ctx, job, err); rescheduleErr != nil {
			return true, fmt.Errorf("rescheduling job %d: %w", job.ID, rescheduleErr)
		}
	}
	return true, nil
}

func (w *Worker) process(ctx context.Context, job Job, logger *slog.Logger) error {
	facts, err := w.extract(ctx, job, logger)
	if err != nil {
		return err
	}

	// An empty extraction is a legitimate outcome, not a failure: a
	// transcript of pure chitchat has nothing durable in it. The checkpoint
	// is already saved, so retrying costs no tokens (PRD §8).
	if len(facts) == 0 {
		logger.Info("no durable facts extracted; completing")
		return w.queue.Complete(ctx, job.ID, nil, nil)
	}

	groups, warnings := Route(facts)

	listing, err := w.treeListing(ctx)
	if err != nil {
		return err
	}

	var filesWritten []string
	for _, group := range groups {
		written, applyWarnings, err := w.applyFile(ctx, group, job.TranscriptID, listing)
		if err != nil {
			return fmt.Errorf("applying %s: %w", group.Path, err)
		}
		warnings = append(warnings, applyWarnings...)
		if written {
			filesWritten = append(filesWritten, group.Path)
			logger.Info("memory file written", "path", group.Path, "facts", len(group.Facts))
		} else {
			logger.Info("memory file skipped; transcript already in ledger", "path", group.Path)
		}
	}

	logger.Info("job complete", "files_written", len(filesWritten), "warnings", len(warnings))
	return w.queue.Complete(ctx, job.ID, filesWritten, warnings)
}

// extract runs LLM call #1, or replays the checkpoint if one exists.
func (w *Worker) extract(ctx context.Context, job Job, logger *slog.Logger) ([]llm.Fact, error) {
	if job.ExtractionResult != nil {
		var facts []llm.Fact
		if err := json.Unmarshal(job.ExtractionResult, &facts); err != nil {
			return nil, fmt.Errorf("replay extraction checkpoint: %w", err)
		}
		logger.Info("replaying extraction checkpoint", "facts", len(facts))
		return facts, nil
	}

	detail, err := w.transcripts.Get(ctx, job.TranscriptID)
	if err != nil {
		return nil, fmt.Errorf("load transcript: %w", err)
	}
	messages, err := w.transcripts.AllMessages(ctx, job.TranscriptID)
	if err != nil {
		return nil, fmt.Errorf("load messages: %w", err)
	}

	listing, err := w.treeListing(ctx)
	if err != nil {
		return nil, err
	}

	// Not wrapped: the provider already prefixes its own errors with
	// "extract:", and double-wrapping made the stored last_error read
	// "extract: extract: ...".
	facts, err := w.provider.Extract(ctx, toLLMTranscript(detail, messages), listing)
	if err != nil {
		return nil, err
	}

	// Checkpoint before doing anything with the facts: from here on retries
	// replay this exact plan rather than re-extracting, which keeps routing
	// stable and per-file dedup meaningful (PRD §8 step 3).
	encoded, err := json.Marshal(facts)
	if err != nil {
		return nil, fmt.Errorf("marshal extraction result: %w", err)
	}
	if err := w.queue.Checkpoint(ctx, job.ID, encoded); err != nil {
		return nil, err
	}
	logger.Info("extraction checkpointed", "facts", len(facts))

	return facts, nil
}

// treeListing returns the paths handed to the LLM, minus the code-owned
// schema doc. The doc is readable and greppable by design (PRD §7), but it
// must never appear as a candidate write target — offering it in the
// listing is exactly how a model would come to propose writing there.
func (w *Worker) treeListing(ctx context.Context) (llm.TreeListing, error) {
	paths, err := w.tree.List(ctx)
	if err != nil {
		return nil, err
	}
	listing := make(llm.TreeListing, 0, len(paths))
	for _, p := range paths {
		if p == objectstore.SchemaObjectName {
			continue
		}
		listing = append(listing, p)
	}
	return listing, nil
}

// toLLMTranscript stitches messages in seq order (AllMessages already
// orders by seq) into the extraction input.
func toLLMTranscript(detail transcripts.TranscriptDetail, messages []transcripts.Message) llm.Transcript {
	out := llm.Transcript{
		ID:         detail.ID,
		OccurredAt: detail.OccurredAt,
		Messages:   make([]llm.Message, 0, len(messages)),
	}
	for _, m := range messages {
		out.Messages = append(out.Messages, llm.Message{Role: m.Role, Content: m.Content})
	}
	return out
}
