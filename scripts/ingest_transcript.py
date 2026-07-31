#!/usr/bin/env python3
"""Convert a plain-text caption transcript into engram's ingestion format,
and optionally POST it to a running instance.

The expected input is caption-style text with timestamp header lines like
"[00:13]->[00:43]" separating chunks of spoken text (blank lines between
chunks) -- the shape you get exporting captions from a YouTube video. Those
headers are stripped and the spoken lines are joined into continuous prose,
then wrapped as the {"text": "..."} shorthand PRD §4 documents for
"unstructured transcripts (meeting notes, pasted logs)" -- which is exactly
what a caption transcript is: one continuous block of pasted text, not a
user/assistant dialogue, so this script does not fabricate a fake speaker
split.

Usage:
    # Just show the converted payload (no server needed):
    python3 scripts/ingest_transcript.py files/talk.txt --user-id alice

    # POST it to a running instance and wait for the pipeline to finish:
    python3 scripts/ingest_transcript.py files/talk.txt --user-id alice \\
        --post --poll --occurred-at 2013-06-01T00:00:00Z

    # Safe to re-run: derives Idempotency-Key from sha256(user_id + text)
    # instead of creating a duplicate transcript each time.
    python3 scripts/ingest_transcript.py files/talk.txt --user-id alice \\
        --post --poll --auto-idempotency-key
"""
from __future__ import annotations

import argparse
import hashlib
import json
import re
import sys
import time
import urllib.error
import urllib.request

TIMESTAMP_HEADER = re.compile(r"^\[\d{1,2}:\d{2}\]->\[\d{1,2}:\d{2}\]$")


def clean_transcript(raw: str) -> str:
    lines = []
    for line in raw.splitlines():
        line = line.strip()
        if not line or TIMESTAMP_HEADER.match(line):
            continue
        lines.append(line)
    text = " ".join(lines)
    return re.sub(r"\s+", " ", text).strip()


def compute_idempotency_key(user_id: str, text: str) -> str:
    """sha256(user_id + text) -- deterministic, so re-running this script on
    the same file for the same user always replays the same transcript
    instead of creating a duplicate. Not the default: it would also collapse
    the "same content, different LLM_PROVIDER" A/B pattern this script is
    commonly used for into a single ingestion, since neither provider config
    nor occurred_at feed the hash. Opt in with --auto-idempotency-key.
    """
    return hashlib.sha256(f"{user_id}:{text}".encode("utf-8")).hexdigest()


def build_payload(user_id: str, text: str, occurred_at: str | None, conversation_id: str | None) -> dict:
    payload: dict = {"user_id": user_id, "text": text}
    if occurred_at:
        payload["occurred_at"] = occurred_at
    if conversation_id:
        payload["conversation_id"] = conversation_id
    return payload


def _request(url: str, method: str, payload: dict | None, headers: dict) -> tuple[int, dict]:
    data = json.dumps(payload).encode("utf-8") if payload is not None else None
    req = urllib.request.Request(url, data=data, method=method)
    if data is not None:
        req.add_header("Content-Type", "application/json")
    for k, v in headers.items():
        req.add_header(k, v)
    try:
        with urllib.request.urlopen(req) as resp:
            return resp.status, json.loads(resp.read())
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read())


def main() -> int:
    ap = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    ap.add_argument("file", help="path to the raw transcript text file")
    ap.add_argument("--user-id", required=True, help="user_id to ingest this transcript for (required by the API)")
    ap.add_argument(
        "--occurred-at", help="RFC3339 event time; omitted defaults to now() server-side"
    )
    ap.add_argument("--conversation-id", help="optional conversation_id to tag the transcript")
    ap.add_argument("--base-url", default="http://localhost:8080", help="engram API base URL")
    ap.add_argument("--post", action="store_true", help="POST the payload instead of just printing it")
    ap.add_argument(
        "--poll", action="store_true", help="after posting, poll until the job reaches a terminal status"
    )
    ap.add_argument("--idempotency-key", help="explicit Idempotency-Key header for the POST, overriding --auto-idempotency-key")
    ap.add_argument(
        "--auto-idempotency-key",
        action="store_true",
        help="derive the Idempotency-Key from sha256(user_id + text), so re-running this script "
        "for the same user/file replays instead of duplicating. Off by default -- it would also "
        "collapse the common 'same content, different LLM_PROVIDER' testing pattern into one ingestion.",
    )
    args = ap.parse_args()

    with open(args.file, "r", encoding="utf-8") as f:
        raw = f.read()
    text = clean_transcript(raw)
    payload = build_payload(args.user_id, text, args.occurred_at, args.conversation_id)

    if not args.post:
        print(json.dumps(payload, indent=2))
        print(f"\n({len(text)} chars of cleaned text)", file=sys.stderr)
        return 0

    idempotency_key = args.idempotency_key
    if not idempotency_key and args.auto_idempotency_key:
        idempotency_key = compute_idempotency_key(args.user_id, text)

    headers = {}
    if idempotency_key:
        headers["Idempotency-Key"] = idempotency_key

    status, body = _request(f"{args.base_url}/transcripts", "POST", payload, headers)
    print(f"POST /transcripts -> {status}")
    print(json.dumps(body, indent=2))
    if status not in (200, 201):
        return 1

    if not args.poll:
        return 0

    transcript_id = body["id"]
    print(f"\npolling {transcript_id} ...", file=sys.stderr)
    deadline = time.time() + 120
    while time.time() < deadline:
        _, detail = _request(f"{args.base_url}/transcripts/{transcript_id}", "GET", None, {})
        job_status = detail.get("status")
        if job_status in ("completed", "completed_with_warnings", "failed"):
            print(f"\nfinal status: {job_status}")
            print(json.dumps(detail, indent=2))
            for path in detail.get("memory_files_written") or []:
                print(f"\n--- {path} ---")
                _, file_body = _request(
                    f"{args.base_url}/memories/{args.user_id}/{path}?format=json", "GET", None, {}
                )
                print(file_body.get("content", file_body))
            return 0 if job_status != "failed" else 1
        time.sleep(2)

    print("timed out waiting for a terminal status", file=sys.stderr)
    return 1


if __name__ == "__main__":
    sys.exit(main())
