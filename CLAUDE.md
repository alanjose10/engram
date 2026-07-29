# engram — repo instructions

## Documentation files

This repo tracks project state across three files with distinct, non-overlapping jobs. When updating one, don't duplicate its content into another — cross-reference instead.

- **`TASKS.md`** — status tracker. Per-milestone checklists (done/pending) with a pointer to the relevant PRD section. Keep entries terse; this file should be scannable at a glance for "what's left."
- **`DECISIONS.md`** — decisions log. The *why* behind non-obvious technical calls: chosen approach, rejected alternatives, the reasoning, and any regressions caught along the way. Organized by milestone, append-only. This is where the reasoning lives — `TASKS.md` should link here (`See DECISIONS.md`) rather than restate it.
- **`docs/memory-wiki-prd.md`** — the design spec. Source of truth for intended behavior; both files above reference its section numbers rather than repeating its content.

When a milestone produces a decision worth remembering later (a deliberate deviation from the PRD, a library choice and why, a bug found and how it was fixed, a judgment call with no single right answer) — record it in `DECISIONS.md`, not as a growing inline blockquote in `TASKS.md`.
