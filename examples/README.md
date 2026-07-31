# Example transcripts

Ready-to-POST payloads used to verify the multi-user (`user_id`) and
per-speaker attribution (`self_role`) features against a real LLM
provider (`LLM_PROVIDER=anthropic` in `.env`). Kept here for regression
testing rather than re-inventing test content each time.

Run with the stack up (`docker compose up -d --build`):

```bash
curl -X POST localhost:8080/transcripts -H 'Content-Type: application/json' -d @examples/priya-personal.json
```

## Files

**`priya-personal.json`** / **`marcus-personal.json`** — two unrelated,
single-user, two-party (`user`/`assistant`) conversations under different
`user_id`s. Post both, then confirm tree isolation:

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

**`meeting-priya.json`** / **`meeting-marcus.json`** — the *same*
five-message, two-speaker (`Priya`/`Marcus`) planning conversation,
ingested twice under different `user_id` + `self_role` pairs. This is
the `self_role` attribution test: each file should only ever contain
facts belonging to the speaker named in its own `self_role`, never the
other speaker's.

```bash
curl -X POST localhost:8080/transcripts -H 'Content-Type: application/json' -d @examples/meeting-priya.json
curl -X POST localhost:8080/transcripts -H 'Content-Type: application/json' -d @examples/meeting-marcus.json

# after both complete:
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

**`alice-thirdparty-info.json`** — `self_role: "Alice"`, but the *other*
speaker (`Bob`) shares durable personal news about himself (moving
cities, an upcoming birthday) mid-conversation. Tests third-party
attribution: does Bob's own disclosure get correctly recorded as *his*,
or does it get dropped or merged into Alice's tree unattributed?

```bash
curl -X POST localhost:8080/transcripts -H 'Content-Type: application/json' -d @examples/alice-thirdparty-info.json

# after it completes:
curl -s "localhost:8080/memories/<user_id used above>/?recursive=true"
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
August 2026, right before his move to New York"*) under whatever
`user_id` you ingest with — still worth re-running after any future
change to `self_role` handling or the extraction prompt, since a silent
regression back to "dropped or misattributed" would be easy to miss
otherwise.

**`personal-text-shorthand.json`** — unambiguous first-person personal
content via the `{"text": ...}` ingestion shorthand (no `messages`
array). Confirms the shorthand's default `self_role` (`"text"`, which
relabels to `"user"` for the model) extracts real facts rather than
coming back empty:

```bash
curl -X POST localhost:8080/transcripts -H 'Content-Type: application/json' -d @examples/personal-text-shorthand.json
```

Last real run: four files (`profile.md`, an event, a person, a project).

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
  transcript `id` instead of `201`.
- **Cross-process parallelism** — `scripts/demo-scale.sh` generates its
  own transcripts on the fly rather than reading from fixtures.
