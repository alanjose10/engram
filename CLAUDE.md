# engram — repo instructions

## Documentation files

This repo tracks project state across three files with distinct, non-overlapping jobs. When updating one, don't duplicate its content into another — cross-reference instead.

- **`TASKS.md`** — status tracker. Per-milestone checklists (done/pending) with a pointer to the relevant PRD section. Keep entries terse; this file should be scannable at a glance for "what's left."
- **`DECISIONS.md`** — decisions log. The *why* behind non-obvious technical calls: chosen approach, rejected alternatives, the reasoning, and any regressions caught along the way. Organized by milestone, append-only. This is where the reasoning lives — `TASKS.md` should link here (`See DECISIONS.md`) rather than restate it.
- **`docs/memory-wiki-prd.md`** — the design spec. Source of truth for intended behavior; both files above reference its section numbers rather than repeating its content.

When a milestone produces a decision worth remembering later (a deliberate deviation from the PRD, a library choice and why, a bug found and how it was fixed, a judgment call with no single right answer) — record it in `DECISIONS.md`, not as a growing inline blockquote in `TASKS.md`.

## Scope: this is a take-home assignment

Optimize for demonstrating the approach clearly, not for exhaustive production coverage. Don't gold-plate.

- **Tests**: write one solid happy-path test (plus the small number of edge cases that define the feature's actual correctness contract — e.g. the validation rules a milestone exists to enforce). For further edge cases that a production suite would cover, add an empty test function that calls `t.Skip("TODO: ...")` naming what it would verify, instead of fully implementing every case. This documents the intended test surface without spending the full budget on it.
- **Nice-to-have features**: anything the PRD marks "if time permits", or functionality that's good practice but not required for a milestone's core goal, gets a `// TODO:` comment explaining what's deferred and why, rather than full implementation.
- **What's exempt from this**: the actual core logic a milestone exists to deliver (the thing being demonstrated) should still be fully implemented and properly tested. This convention trims the edges, not the point of the exercise.
- Revisit deferred items only if time remains after the core milestones are done.
