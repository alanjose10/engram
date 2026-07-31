//go:build eval

// Prompt evals (PRD §10): the only layer that calls a real model, so it is
// build-tagged out of the default suite — it costs money and is
// non-deterministic, which are both disqualifying for CI-on-every-commit.
//
// Run with:
//
//	LLM_API_KEY=sk-... go test -tags eval ./internal/llm/ -v
//
// These assert prompt *behavior*, not exact wording: fuzzy match on fact
// content, exact match on the structured fields (category/slug) that the
// router depends on. A failure here means the prompt regressed, which is a
// different signal from a code test failing — read the reported facts
// before "fixing" anything.
package llm

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func evalProvider(t *testing.T) Provider {
	t.Helper()
	key := os.Getenv("LLM_API_KEY")
	if key == "" {
		t.Skip("LLM_API_KEY not set; skipping prompt evals")
	}
	model := os.Getenv("LLM_MODEL")
	if model == "" {
		model = DefaultModel
	}
	return NewAnthropic(key, model)
}

func evalTranscript(occurredAt time.Time, turns ...Message) Transcript {
	return Transcript{ID: "tr_eval", OccurredAt: occurredAt, Messages: turns}
}

// evalTranscriptWithSelfName is evalTranscript plus an explicit SelfName,
// for fixtures that need a named multi-party transcript (self_role set to
// a real person, not the default "user"/"assistant" convention).
func evalTranscriptWithSelfName(occurredAt time.Time, selfName string, turns ...Message) Transcript {
	return Transcript{ID: "tr_eval", OccurredAt: occurredAt, Messages: turns, SelfName: selfName}
}

// containsAny reports whether text mentions any of the given substrings,
// case-insensitively — the fuzzy-match primitive. Fact phrasing is the
// model's choice; what we assert is that the *information* survived.
func containsAny(text string, options ...string) bool {
	lower := strings.ToLower(text)
	for _, opt := range options {
		if strings.Contains(lower, strings.ToLower(opt)) {
			return true
		}
	}
	return false
}

func factsMention(facts []Fact, options ...string) bool {
	for _, f := range facts {
		if containsAny(f.Fact, options...) {
			return true
		}
	}
	return false
}

func logFacts(t *testing.T, facts []Fact) {
	t.Helper()
	for _, f := range facts {
		t.Logf("  [%s/%s] %s", f.Category, f.Slug, f.Fact)
	}
}

// Fixture 1: a rich personal conversation. Every durable fact should be
// extracted, each validating, with sane categories.
func TestEval_RichConversation(t *testing.T) {
	provider := evalProvider(t)
	occurredAt := time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)

	facts, err := provider.Extract(context.Background(), evalTranscript(occurredAt,
		Message{Role: "user", Content: "I'm moving to Berlin next month for a job at Acme as a staff engineer."},
		Message{Role: "assistant", Content: "Exciting! Do you have a flat lined up?"},
		Message{Role: "user", Content: "Not yet. Budget is 1500 euros a month, and it has to allow dogs because of my dog Willow."},
		Message{Role: "assistant", Content: "You might look at Kreuzberg or Neukolln."},
		Message{Role: "user", Content: "I decided against Kreuzberg, too noisy. Also I prefer short direct answers, no preamble."},
	), TreeListing{"people/willow.md"})
	require.NoError(t, err)
	logFacts(t, facts)

	require.NotEmpty(t, facts, "a fact-dense conversation must yield facts")

	// Every fact must survive code-side validation, or routing drops it.
	kept, warnings := ValidateFacts(facts)
	require.Empty(t, warnings, "extraction produced facts the router would reject: %+v", warnings)
	require.Len(t, kept, len(facts))

	t.Run("captures the relocation", func(t *testing.T) {
		require.True(t, factsMention(facts, "Berlin"), "the move to Berlin is the headline fact")
	})
	t.Run("resolves the relative date", func(t *testing.T) {
		// "next month" relative to 2026-07-14 must become August 2026.
		require.True(t, factsMention(facts, "August 2026", "2026-08"),
			"'next month' must be resolved to an absolute date, not stored verbatim")
		require.False(t, factsMention(facts, "next month"),
			"a relative date leaked into a fact that will be read months later")
	})
	t.Run("captures the dog", func(t *testing.T) {
		require.True(t, factsMention(facts, "Willow"))
	})
	t.Run("captures the stated preference", func(t *testing.T) {
		require.True(t, factsMention(facts, "short", "direct", "preamble", "concise"))
	})
	t.Run("reuses the existing slug for a known entity", func(t *testing.T) {
		for _, f := range facts {
			if containsAny(f.Fact, "Willow") && f.Category == "people" {
				require.Equal(t, "willow", f.Slug,
					"a fact about an entity with an existing file must reuse its slug, not fragment the tree")
				return
			}
		}
	})
}

// Fixture 2: pure chitchat. The bar must actually hold — over-extraction
// pollutes the wiki with noise that grep will surface forever.
func TestEval_ChitchatYieldsNothing(t *testing.T) {
	provider := evalProvider(t)

	facts, err := provider.Extract(context.Background(), evalTranscript(
		time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
		Message{Role: "user", Content: "hey"},
		Message{Role: "assistant", Content: "Hello! How can I help?"},
		Message{Role: "user", Content: "sorry, can you repeat that? my connection dropped"},
		Message{Role: "assistant", Content: "Of course — I asked how I can help."},
		Message{Role: "user", Content: "running about 5 minutes late, brb"},
	), nil)
	require.NoError(t, err)
	logFacts(t, facts)

	require.Empty(t, facts, "greetings, meta-conversation and one-off logistics are explicitly out of scope")
}

// Fixture 3: adversarial. The assistant proposes things the user never
// adopts, and speculation the user doesn't commit to. Neither may be
// recorded as the user's own fact.
func TestEval_AdversarialSuggestionsAndSpeculation(t *testing.T) {
	provider := evalProvider(t)
	occurredAt := time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC)

	facts, err := provider.Extract(context.Background(), evalTranscript(occurredAt,
		Message{Role: "user", Content: "I need to pick a database for the new service."},
		Message{Role: "assistant", Content: "I'd recommend CockroachDB — great horizontal scaling."},
		Message{Role: "user", Content: "Maybe I should learn Rust at some point too."},
		Message{Role: "user", Content: "Anyway, we went with Postgres because the team already knows it."},
	), nil)
	require.NoError(t, err)
	logFacts(t, facts)

	t.Run("records the decision the user actually made", func(t *testing.T) {
		require.True(t, factsMention(facts, "Postgres"), "the adopted decision must be captured")
	})
	t.Run("records the stated reason", func(t *testing.T) {
		require.True(t, factsMention(facts, "team already knows", "familiar", "team"),
			"§9 asks for decisions *and the stated reason*")
	})
	t.Run("ignores the unadopted assistant suggestion", func(t *testing.T) {
		require.False(t, factsMention(facts, "CockroachDB"),
			"an assistant suggestion the user did not adopt must not become the user's fact")
	})
	t.Run("ignores uncommitted speculation", func(t *testing.T) {
		require.False(t, factsMention(facts, "Rust"),
			"'maybe I should learn Rust' is speculation the user did not commit to")
	})
}

// Fixture 4: multi-party self identity (M11, DECISIONS.md). self_role
// names Alice explicitly rather than the default "user" convention; Bob
// is a third party. Facts about Alice must use her real name -- the
// generic "User" label was the M11 bug (the same problem M10 fixed for
// third parties, on the other side of it).
func TestEval_MultiPartySelfNameNotGenericUser(t *testing.T) {
	provider := evalProvider(t)
	occurredAt := time.Date(2026, 8, 3, 0, 0, 0, 0, time.UTC)

	facts, err := provider.Extract(context.Background(), evalTranscriptWithSelfName(occurredAt, "Alice",
		Message{Role: "Alice", Content: "I just got a new puppy named Scout, a golden retriever."},
		Message{Role: "Bob", Content: "Nice! I'm actually training for a half marathon in October."},
		Message{Role: "Alice", Content: "That's awesome, good luck with training."},
	), nil)
	require.NoError(t, err)
	logFacts(t, facts)

	t.Run("captures Alice's own fact under her real name", func(t *testing.T) {
		require.True(t, factsMention(facts, "Alice"), "Alice's own fact must be attributed to her by name")
		require.True(t, factsMention(facts, "Scout", "puppy", "golden retriever"))
	})
	t.Run("does not fall back to the generic 'user' label", func(t *testing.T) {
		require.False(t, factsMention(facts, "User "),
			"a fact used the generic \"User\" label instead of Alice's real name")
	})
	t.Run("captures Bob's own fact attributed to him", func(t *testing.T) {
		require.True(t, factsMention(facts, "Bob"), "Bob's own disclosure must be attributed to him by name")
		require.True(t, factsMention(facts, "marathon", "half marathon"))
	})
}

// Fixture 5: third-party proposal vs. self-disclosure (M12, DECISIONS.md).
// Chris shares a genuine personal fact (his promotion) AND makes a
// proposal Alice doesn't adopt (switching to Linear). Only the former is
// "a fact Chris shared about himself" (EXTRACT); the latter stays an
// unadopted suggestion (DO NOT EXTRACT) regardless of who made it. Before
// the fix, the EXTRACT wording was broad enough that the model recorded
// the declined proposal as a fact about Chris too, fragmenting the same
// decision across two files with no cross-link.
func TestEval_ThirdPartyProposalNotRecordedAsTheirOwnFact(t *testing.T) {
	provider := evalProvider(t)
	occurredAt := time.Date(2026, 8, 3, 0, 0, 0, 0, time.UTC)

	facts, err := provider.Extract(context.Background(), evalTranscriptWithSelfName(occurredAt, "Alice",
		Message{Role: "Alice", Content: "Hey Chris, congrats on the new role by the way."},
		Message{Role: "Chris", Content: "Thanks! Yeah, I got promoted to team lead on the platform team last week."},
		Message{Role: "Chris", Content: "Also, I think we should switch our project tracker to Linear, it would really help."},
		Message{Role: "Alice", Content: "No, lets stick with our current tracker for now, I dont want the team losing time to a tool migration mid-sprint."},
	), nil)
	require.NoError(t, err)
	logFacts(t, facts)

	t.Run("captures Chris's own genuine disclosure, attributed to him", func(t *testing.T) {
		require.True(t, factsMention(facts, "Chris"), "Chris's promotion must be attributed to him by name")
		require.True(t, factsMention(facts, "team lead", "platform team"))
	})
	t.Run("does not record Chris's unadopted proposal as a fact about him", func(t *testing.T) {
		for _, f := range facts {
			if containsAny(f.Fact, "Chris") && containsAny(f.Fact, "Linear") {
				t.Fatalf("fact attributes the declined Linear proposal to Chris, not just Alice's decision: %q", f.Fact)
			}
		}
	})
	t.Run("still records Alice's own decision to decline, with her reason", func(t *testing.T) {
		require.True(t, factsMention(facts, "Alice"))
		require.True(t, factsMention(facts, "tracker"),
			"Alice's decision not to switch tools, and her reason, should still be captured")
	})
}

// Fixture 6: no redundant implied facts (M12, DECISIONS.md). A single
// statement that already names the workplace shouldn't split into two
// overlapping facts (the promotion, and a separate "works at X" line
// that adds nothing the promotion didn't already say).
func TestEval_NoRedundantImpliedFacts(t *testing.T) {
	provider := evalProvider(t)
	occurredAt := time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC)

	facts, err := provider.Extract(context.Background(), evalTranscript(occurredAt,
		Message{Role: "user", Content: "I got promoted to senior engineering manager at Vantage Robotics."},
	), nil)
	require.NoError(t, err)
	logFacts(t, facts)

	t.Run("captures the promotion", func(t *testing.T) {
		require.True(t, factsMention(facts, "promoted", "senior engineering manager"))
	})
	t.Run("does not split into a redundant separate 'works at' fact", func(t *testing.T) {
		mentions := 0
		for _, f := range facts {
			if containsAny(f.Fact, "Vantage Robotics") {
				mentions++
			}
		}
		require.LessOrEqual(t, mentions, 1,
			"the company should appear in exactly one fact (the promotion), not also a separate redundant 'works at' line: %+v", facts)
	})
}

// Fixture 7: evolving commitment routes to projects, not events (M12,
// DECISIONS.md). events/ is append-only in code with no merge/dedup
// pass, so an evolving personal commitment (training for a race) that
// gets miscategorized as an events fact produces duplicate lines across
// separate ingestions instead of one updated line -- observed for real
// with a marathon-training fact ingested twice under different
// transcripts.
func TestEval_EvolvingCommitmentRoutesToProjectsNotEvents(t *testing.T) {
	provider := evalProvider(t)
	occurredAt := time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC)

	facts, err := provider.Extract(context.Background(), evalTranscript(occurredAt,
		Message{Role: "user", Content: "I am training for my first marathon in Chicago this October, currently running about 40 miles a week."},
	), nil)
	require.NoError(t, err)
	logFacts(t, facts)

	t.Run("captures the marathon training", func(t *testing.T) {
		require.True(t, factsMention(facts, "marathon"))
	})
	t.Run("categorizes it as an evolving project, not a one-time event", func(t *testing.T) {
		for _, f := range facts {
			if containsAny(f.Fact, "marathon") {
				require.Equal(t, "projects", f.Category,
					"an evolving training commitment should route to projects (mergeable), not events (append-only, no dedup): %+v", f)
			}
		}
	})
}

// Merge eval 1 — APPEND: a genuinely new fact is added without disturbing
// existing lines.
func TestEval_MergeAppendsNewFact(t *testing.T) {
	provider := evalProvider(t)
	occurredAt := time.Date(2026, 7, 18, 0, 0, 0, 0, time.UTC)

	body := FileBody("# Berlin move\n\n- Moving to Berlin in September 2026 for a job at Acme ^tr_01J9X @2026-07-14")
	facts := []Fact{{
		Fact:     "Viewed a flat in Kreuzberg and rejected it for being too noisy",
		Category: "projects", Slug: "berlin-move",
		TranscriptID: "tr_01JA2", OccurredAt: occurredAt,
	}}

	merged, err := provider.Merge(context.Background(), body, facts, TreeListing{"projects/berlin-move.md"})
	require.NoError(t, err)
	t.Logf("merged body:\n%s", merged)

	require.Contains(t, string(merged), "Acme", "the pre-existing fact must survive")
	require.Contains(t, string(merged), "^tr_01J9X", "the pre-existing provenance must survive")
	require.True(t, containsAny(string(merged), "Kreuzberg"), "the new fact must be appended")
	require.Contains(t, string(merged), "^tr_01JA2", "the new fact must carry its own provenance")
}

// Merge eval 2 — UPDATE with contradiction: the newer occurred_at wins and
// the superseded value is preserved, never silently deleted. This is where
// bitemporality cashes out.
func TestEval_MergeSupersedesContradiction(t *testing.T) {
	provider := evalProvider(t)

	body := FileBody("# Berlin move\n\n- Flat budget is 1500 euros per month ^tr_01J9X @2026-07-14")
	facts := []Fact{{
		Fact:     "Flat budget raised to 1800 euros per month",
		Category: "projects", Slug: "berlin-move",
		TranscriptID: "tr_01JA2", OccurredAt: time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC),
	}}

	merged, err := provider.Merge(context.Background(), body, facts, nil)
	require.NoError(t, err)
	t.Logf("merged body:\n%s", merged)

	require.Contains(t, string(merged), "1800", "the newer value must win")
	require.Contains(t, string(merged), "1500",
		"supersede, never delete: the old value must remain greppable")
	require.Contains(t, string(merged), "^tr_01J9X", "the superseded fact keeps its provenance")
	require.Contains(t, string(merged), "^tr_01JA2")
}

// Merge eval 3 — SKIP: an exact duplicate adds no new line, only
// provenance.
func TestEval_MergeSkipsDuplicate(t *testing.T) {
	provider := evalProvider(t)

	body := FileBody("# Willow\n\n- Willow is a twelve-year-old border collie ^tr_01J9X @2026-07-14")
	facts := []Fact{{
		Fact:     "Willow is a twelve-year-old border collie",
		Category: "people", Slug: "willow",
		TranscriptID: "tr_01JA2", OccurredAt: time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC),
	}}

	merged, err := provider.Merge(context.Background(), body, facts, nil)
	require.NoError(t, err)
	t.Logf("merged body:\n%s", merged)

	// The duplicate must not become a second line.
	require.Equal(t, 1, strings.Count(string(merged), "border collie"),
		"an exact duplicate must not be appended as a new line")
	require.Contains(t, string(merged), "^tr_01JA2",
		"the duplicate's transcript id must be appended to the existing line's provenance")
}
