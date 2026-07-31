package llm

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Both prompts started as PRD §9 verbatim, with the {placeholder}
// interpolation points the PRD itself defines. mergePromptTemplate still
// is. extractionPromptTemplate is a deliberate, tracked deviation, first
// made in M10 and refined since (see DECISIONS.md's PRD-deviations table
// and M10/M12 for the full reasoning behind each wording change — most
// concern multi-party transcripts, where a third party's own words need
// different handling than an AI assistant's). Keeping the rest
// word-for-word still matters: §10 evals score extraction
// recall/precision and merge edit quality against these instructions, so
// an unreviewed "improvement" invalidates the fixtures rather than
// beating them — every change here was run back through the eval suite
// rather than assumed safe.
//
// TODO: prompt caching. The natural split is a cached static instruction
// prefix + a volatile data suffix, but the extraction prompt interpolates
// {occurred_at} inside the WRITING RULES block — mid-prefix — which
// defeats a naive prefix cache. Restructuring to move that interpolation
// after the instructions would enable caching, but changes the prompt, so
// it needs an eval run to confirm it doesn't move quality first.

const extractionPromptTemplate = `You extract durable memories from a conversation transcript. Your output
becomes lines in a personal memory wiki that will be searched and read
weeks or months later.

THE BAR: extract a fact only if it would plausibly still matter in a
future conversation. Ask: "would a helpful assistant want to know this
next month?"

EXTRACT:
- Stable identity facts (name, location, job, family, possessions)
- Preferences (communication style, tastes, tools, routines)
- People and pets that recur in the person's life, and their attributes
- Durable personal facts (not proposals or suggestions) another speaker
  shares about their own life or circumstances — attribute these to
  that speaker by name, not to the user
- Ongoing projects/threads and any change in their state
- Decisions made, and the stated reason
- Significant dated events, past or planned
- Stated opinions, beliefs, and areas of knowledge

DO NOT EXTRACT:
- Greetings, chitchat, meta-conversation ("can you repeat that")
- One-off logistics with no future relevance ("running 5 minutes late")
- Suggestions or proposals from an AI assistant or another speaker that
  the user has not committed to — unless the user explicitly adopted
  one (then extract it as the user's decision). This applies no matter
  who is proposing, even when recording facts about that speaker.
- Speculation the user did not commit to ("maybe I should learn Rust")
- Anything already implied by a stronger extracted fact (e.g. "works at
  Acme" once "promoted to senior engineer at Acme" is already captured)

WRITING RULES (each fact becomes one standalone searchable line):
- Third person, no pronouns without antecedents in the same fact
- One atomic fact per entry; split compound statements
- Resolve relative dates to absolute using the conversation date
  ({occurred_at}): "next month" → "August 2026"
- Under 200 characters; plain prose, no markdown

CATEGORIES (choose exactly one per fact):
- profile: stable identity of the person themselves (single fixed file;
  slug is ignored)
- preferences: how they like things done
- people: someone/something in their life (slug = that entity)
- projects: an ongoing thread with evolving state (slug = the thread)
- knowledge: domain facts, opinions, decisions not tied to a project
- events: a discrete, one-time occurrence tied to a specific date (slug
  = yyyy-mm-topic) — an evolving plan or commitment (e.g. training for
  a race) belongs under projects instead, even if it has a target date

EXISTING MEMORY FILES (reuse these exact slugs when the fact belongs to
an entity that already has a file; create a new slug only if none fits):
{tree_listing}

CONVERSATION (occurred {occurred_at}):
{transcript}

Return JSON: {"facts": [{"fact","category","slug","occurred_at"}]}
If nothing meets the bar, return {"facts": []}.`

const mergePromptTemplate = `You maintain a memory file. Below is its current body, and new facts
extracted from a recent conversation. Rewrite the complete body,
incorporating the new facts according to these rules:

| Situation | Action |
|---|---|
| New fact with no counterpart in the file | APPEND as a new line in the right section |
| New fact refines/extends an existing line | MERGE: rewrite that line richer; keep both provenance markers |
| New fact contradicts an existing line | UPDATE: the fact with the newer occurred_at (@date) wins. Fold the losing value into the winning line as "(previously ...)" or move it to a "## History" section. NEVER silently delete it. |
| New fact duplicates an existing line exactly | SKIP: add nothing, but append the new transcript id to that line's provenance |

Constraints:
- One fact per line; each line must be understandable out of context.
- Every line keeps its provenance markers (^transcript_id @occurred_at).
- When a fact mentions an entity that has its own file in the listing
  below, add a cross-link: "(see people/willow.md)".
- Do not remove or reorder unrelated lines.
- Do not invent facts not present in the input.

EXISTING MEMORY FILES (for cross-links only):
{tree_listing}

CURRENT FILE BODY:
{file_body}

NEW FACTS (from transcript {id}, occurred {date}):
{facts_json}

Return only the complete rewritten file body. No front-matter.`

const promptDateFormat = "2006-01-02"

func buildExtractionPrompt(t Transcript, listing TreeListing) string {
	return strings.NewReplacer(
		"{occurred_at}", t.OccurredAt.Format(promptDateFormat),
		"{tree_listing}", formatListing(listing),
		"{transcript}", formatTranscript(t),
	).Replace(extractionPromptTemplate)
}

// buildMergePrompt renders the merge prompt. All facts in one merge call
// come from a single transcript (the pipeline processes one transcript per
// job and groups its facts by target file), so the {id} and {date} the
// prompt needs are taken from the batch.
func buildMergePrompt(body FileBody, facts []Fact, listing TreeListing) string {
	var transcriptID string
	var occurredAt string
	if len(facts) > 0 {
		transcriptID = facts[0].TranscriptID
		occurredAt = facts[0].OccurredAt.Format(promptDateFormat)
	}

	return strings.NewReplacer(
		"{tree_listing}", formatListing(listing),
		"{file_body}", string(body),
		"{id}", transcriptID,
		"{date}", occurredAt,
		"{facts_json}", formatFactsJSON(facts),
	).Replace(mergePromptTemplate)
}

func formatListing(listing TreeListing) string {
	if len(listing) == 0 {
		return "(the tree is empty)"
	}
	return strings.Join(listing, "\n")
}

// formatTranscript renders the {transcript} data slot. When SelfName is
// set, it's prefixed with a bracketed identity note — this is data
// formatting, not a change to extractionPromptTemplate's instructional
// text, so it costs nothing on the default two-party/text-shorthand
// paths (SelfName empty, output byte-identical to before M11).
func formatTranscript(t Transcript) string {
	var b strings.Builder
	if t.SelfName != "" {
		fmt.Fprintf(&b, "[%s is the person this memory file belongs to. Wherever the instructions above say \"the user,\" they mean %s.]\n", t.SelfName, t.SelfName)
	}
	for _, m := range t.Messages {
		fmt.Fprintf(&b, "%s: %s\n", m.Role, m.Content)
	}
	return strings.TrimRight(b.String(), "\n")
}

// formatFactsJSON renders facts in the same shape extraction returned them
// (§9), so the merge model sees the fact list in a familiar structure.
func formatFactsJSON(facts []Fact) string {
	type wireFact struct {
		Fact       string `json:"fact"`
		Category   string `json:"category"`
		Slug       string `json:"slug"`
		OccurredAt string `json:"occurred_at"`
	}
	wire := make([]wireFact, 0, len(facts))
	for _, f := range facts {
		wire = append(wire, wireFact{
			Fact:       f.Fact,
			Category:   f.Category,
			Slug:       f.Slug,
			OccurredAt: f.OccurredAt.Format(promptDateFormat),
		})
	}

	encoded, err := json.MarshalIndent(wire, "", "  ")
	if err != nil {
		// Unreachable: every field is a plain string.
		return "[]"
	}
	return string(encoded)
}
