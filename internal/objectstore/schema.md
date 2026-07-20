# Memory Tree Schema

This file documents the structure of this memory wiki. It is written and
owned by the engram service itself — the extraction and merge pipeline
never edits it.

## Top-level layout

- `profile.md` — Who is this person? Stable identity (single fixed file).
- `preferences/` — How do they like things done?
- `people/` — Who do they know? One file per recurring person or pet.
- `projects/` — What are they working on? Threads with evolving state.
- `knowledge/` — What do they know, believe, or have decided? Catch-all
  category — nothing is dropped for lack of a better fit.
- `events/` — What happened, or will happen? Dated, append-only.

Files and subdirectories may be created below these six categories; new
top-level categories are never created.

## Naming

- Lowercase kebab-case slugs, e.g. `people/willow.md`.
- Dates appear in filenames only under `events/`, formatted
  `events/yyyy-mm-topic.md`.
- Directory depth is capped at 3 levels below `memories/`.

## File anatomy

    ---
    path: projects/berlin-move.md
    updated_at: 2026-07-15T10:04:22Z
    source_transcripts: [tr_01J9X, tr_01JA2]
    ---

    # Berlin move

    - Moving to Berlin in September 2026 for a job at Acme ^tr_01J9X @2026-07-14
    - Flat budget €1,500/month, must allow dogs (see people/willow.md) ^tr_01J9X @2026-07-14

Each line is one self-contained fact, followed by a provenance marker
(`^transcript_id @occurred_at`) recording which transcript it came from
and when it happened. The default read view strips provenance markers and
front-matter; pass `?provenance=true` to see them.

## How facts get merged

- A new fact with no counterpart in a file is appended.
- A fact that refines an existing line is merged into it.
- A fact that contradicts an existing line: the newer `occurred_at` wins;
  the losing value is preserved as history, never silently deleted.
- A fact that exactly duplicates an existing line adds its provenance to
  that line and nothing else.

`events/` files are append-only by construction: new entries are always
added, never merged or rewritten.
