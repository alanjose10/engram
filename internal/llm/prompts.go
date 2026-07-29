package llm

// Prompt text lives here so the provider plumbing (auth, structured
// output, error handling) stays separate from prompt quality.
//
// TODO(M4): replace both constants with the verbatim prompts from PRD §9,
// including the full EXTRACT / DO NOT EXTRACT / WRITING RULES / CATEGORIES
// sections and the merge policy table (APPEND / MERGE / UPDATE / SKIP).
// The placeholders below are deliberately minimal — enough to exercise the
// API path end to end, not enough to judge extraction quality against.

const extractSystemPrompt = `You extract durable memories from a conversation transcript.
Extract a fact only if it would plausibly still matter in a future conversation.
Each fact must be one standalone, searchable sentence in the third person.
Choose exactly one category per fact: profile, preferences, people, projects, knowledge, events.`

const mergeSystemPrompt = `You maintain a memory file. Rewrite its complete body, incorporating the
new facts. Keep one fact per line, each understandable out of context.
Do not remove unrelated lines. Do not invent facts. Return only the body — no front-matter.`
