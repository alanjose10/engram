# Example transcripts

Ready-to-POST payloads used to verify the multi-user (`user_id`) and
per-speaker attribution (`self_role`) features against a real LLM
provider (`LLM_PROVIDER=anthropic` in `.env`). Kept here for regression
testing rather than re-inventing test content each time.

Numeric prefixes define the order they're meant to be ingested in —
some later files build on earlier ones (`0007` merges into a file `0006`
creates). Run them all in order, idempotently, with:

```bash
go run scripts/seed_examples.go
```

Re-running that script is a no-op for anything already ingested (each
file's `Idempotency-Key` is derived from `sha256(user_id + messages)`,
so unchanged files always replay rather than duplicate) — safe to rerun
after adding a new numbered file, the same way you'd rerun a migration
runner. See the script itself for details.

To run one file by hand instead:

```bash
curl -X POST localhost:8080/transcripts -H 'Content-Type: application/json' -d @examples/0001_priya-personal.json
```

## Files, in ingestion order

**`0001_priya-personal.json`** / **`0002_marcus-personal.json`** — two
unrelated, single-user, two-party (`user`/`assistant`) conversations
under different `user_id`s. Confirm tree isolation after both complete:

```bash
curl -s "localhost:8080/memories/priya/?recursive=true"
curl -s "localhost:8080/memories/marcus/?recursive=true"

# cross-user reads must 404 -- swap the paths and the user_id in the URL
curl -o /dev/null -w '%{http_code}\n' localhost:8080/memories/priya/projects/some-marcus-file.md
```

Last real run: Priya's transcript cleared the extraction bar for exactly
one fact (`people/biscuit.md`) — the job/project statements didn't make
the cut that time, which is a legitimate model judgment call, not a
pipeline bug (real extraction isn't deterministic the way the stub is;
re-running may extract differently). Marcus's produced four files
(`profile.md`, a project, a person, a project).

**`0003_meeting-priya.json`** / **`0004_meeting-marcus.json`** — the
*same* five-message, two-speaker (`Priya`/`Marcus`) planning
conversation, ingested twice under different `user_id` + `self_role`
pairs. This is the `self_role` attribution test: each file should only
ever contain facts belonging to the speaker named in its own
`self_role`, never the other speaker's.

```bash
curl -s "localhost:8080/memories/priya/projects/retrofit-inspection.md?format=json"
curl -s "localhost:8080/memories/marcus/projects/retrofit-inspection.md?format=json"
```

Last real run: Priya's copy contained only her own statement (the
September launch date); her one-off "taking the cat to the vet" logistics
line was correctly excluded as not durable. Marcus's copy contained his
own agreement plus his checklist commitment, and *not* Priya's vet
appointment. Marcus's job also came back `completed_with_warnings` once
— the model proposed an invalid slug (`projects/chicago-marathon-2026`,
which contains a `/`) for his marathon fact; validation caught it and
recorded a warning rather than silently dropping the fact or writing a
bad path. Worth re-checking on every run since model output isn't fixed.

**`0005_personal-text-shorthand.json`** — unambiguous first-person
personal content via the `{"text": ...}` ingestion shorthand (no
`messages` array). Confirms the shorthand's default `self_role`
(`"text"`, which still relabels to `"user"` for the model — the one case
that still does, see `DECISIONS.md` M11) extracts real facts rather than
coming back empty:

```bash
curl -s "localhost:8080/memories/textshorthand-check/?recursive=true"
```

Last real run: four files (`profile.md`, an event, a person, a project).

**`0006_alice-thirdparty-info.json`** — `self_role: "Alice"`, but the
*other* speaker (`Bob`) shares durable personal news about himself
(moving cities, an upcoming birthday) mid-conversation. Tests third-party
attribution: does Bob's own disclosure get correctly recorded as *his*,
or does it get dropped or merged into Alice's tree unattributed? Creates
`people/bob.md`, which `0007` below extends.

```bash
curl -s "localhost:8080/memories/alice/?recursive=true"
```

**Originally found a real bug, since fixed (M10, `DECISIONS.md`):** the
first run of this exact test showed Bob's move written into *Alice's*
tree with the attribution stripped (`"Moving to New York in early August
2026."`, no subject), and his birthday fact dropped entirely. Root cause
was `toLLMTranscript` relabeling every non-self speaker to the literal
role `"assistant"`, which erased *which* third party the content was
about. Fixed by keeping third parties under their own name/role instead
of relabeling them, plus an explicit prompt rule for attributing a third
party's own facts to them by name. Re-running this example now correctly
produces `people/bob.md` (*"Bob is moving to New York"*) and
`events/2026-08-bob-birthday.md` (*"Bob's birthday is the first week of
August 2026, right before his move to New York"*) — still worth
re-checking after any future change to `self_role` handling or the
extraction prompt, since a silent regression back to "dropped or
misattributed" would be easy to miss otherwise.

**`0007_alice-team-meeting.json`** — a five-person-turn team meeting:
Alice, Bob (returning from `0006`), and a new third person, Chris.
**Depends on `0006` having run first** — Bob's line here ("found an
apartment in Brooklyn") is a refinement of his `0006` fact, testing
*merge* behavior on an existing third-party file, not just fresh-file
creation. Also covers: a brand new third party (Chris) getting his own
file; an unadopted suggestion (Chris proposing a tool switch) correctly
becoming *Alice's decision to decline, with her stated reason* rather
than being dropped or wrongly recorded as adopted; an adopted proposal
(Bob's dinner invite) becoming a joint fact; and Alice's own independent
decision extracting cleanly amid all the multi-party noise.

```bash
curl -s "localhost:8080/memories/alice/people/bob.md?format=json"      # merged, not overwritten
curl -s "localhost:8080/memories/alice/people/chris.md?format=json"    # new third party
curl -s "localhost:8080/memories/alice/knowledge/project-tracker-tools.md?format=json"
curl -s "localhost:8080/memories/alice/events/2026-08-dinner-bob.md?format=json"
curl -s "localhost:8080/memories/alice/projects/product-launch.md?format=json"
```

Last real run: all five facts landed correctly, attributed by name
throughout (*"Alice and Bob planned dinner"*, not *"User and Bob"* — the
M11 fix, `DECISIONS.md`), with zero warnings.

## Not included here

- **A real caption-style transcript** (`files/how_to_make_stress_your_friend.txt`)
  — convert and post via `scripts/ingest_transcript.py`. Notably, this
  *specific* transcript (a TED talk) reliably extracts **zero** facts even
  though it's grammatically first-person: it reads as a public speech
  (audience laughter/applause markers, an interviewer Q&A at the end)
  rather than personal disclosure, and a real model apparently picks up
  on that distinction. Useful as a deliberate "should this extract
  nothing" regression check, distinct from the shorthand example above.
- **Idempotency replay** — no separate fixture needed; run
  `scripts/ingest_transcript.py <file> --user-id <id> --post --poll --auto-idempotency-key`
  twice and confirm the second call returns `200` with the same
  transcript `id` instead of `201`. (`scripts/seed_examples.go` above
  demonstrates the same property across this whole directory at once.)
- **Cross-process parallelism** — `scripts/demo-scale.sh` generates its
  own transcripts on the fly rather than reading from fixtures.
