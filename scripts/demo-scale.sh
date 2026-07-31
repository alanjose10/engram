#!/usr/bin/env bash
# Demonstrates that scaling the worker service out is safe: jobs for
# different users run concurrently, jobs for the same user never overlap,
# and everything still reaches a terminal status.
#
# Destructive: runs `docker compose down -v`, so any existing local data is
# discarded before the fresh migration (transcripts.user_id is NOT NULL
# with no default) can apply.
#
# Usage: scripts/demo-scale.sh [worker-replicas]
set -euo pipefail
cd "$(dirname "$0")/.."

REPLICAS="${1:-3}"
BASE_URL="http://localhost:${API_PORT:-8080}"

echo "==> tearing down any existing stack (fresh volumes needed for the user_id migration)"
docker compose down -v

echo "==> building and starting the stack with worker scaled to ${REPLICAS}"
docker compose up -d --build --scale "worker=${REPLICAS}"

echo "==> waiting for the API to report healthy"
for _ in $(seq 1 30); do
  if curl -sf "${BASE_URL}/healthz" >/dev/null; then
    break
  fi
  sleep 1
done
curl -sf "${BASE_URL}/healthz" || { echo "stack never became healthy"; exit 1; }

echo "==> posting transcripts across 3 users, 3 each, concurrently"
USERS=(alice bob carol)
for user in "${USERS[@]}"; do
  for i in 1 2 3; do
    curl -sf -X POST "${BASE_URL}/transcripts" \
      -H 'Content-Type: application/json' \
      -d "{\"user_id\":\"${user}\",\"text\":\"${user} demo transcript ${i}: a fact worth remembering, occurrence ${i}\"}" \
      >/dev/null &
  done
done
wait

echo "==> waiting for the queue to drain"
for _ in $(seq 1 30); do
  pending=$(docker compose exec -T postgres psql -U engram -d engram -tAc \
    "SELECT count(*) FROM jobs WHERE status IN ('pending','processing')")
  if [ "${pending}" -eq 0 ]; then
    break
  fi
  sleep 1
done

echo
echo "==> job status breakdown (everything must be terminal)"
docker compose exec -T postgres psql -U engram -d engram -c \
  "SELECT status, count(*) FROM jobs GROUP BY status"

echo
echo "==> worker log lines showing claim/complete interleaving across users"
docker compose logs worker --no-color 2>&1 | grep -E '"msg":"job (claimed|complete)"' | tail -50

echo
echo "==> cross-checking: no two jobs for the SAME user_id actually processed concurrently"
echo "    (a job that loses the per-user lock race gets requeued immediately, which is"
echo "    expected contention, not a violation -- only completed/failed jobs count as a"
echo "    real processing window, paired up by job_id rather than by log order)."
docker compose logs worker --no-color 2>&1 \
  | grep -E '"msg":"(job claimed|job complete|job failed|user already locked)' \
  | python3 -c '
import json, re, sys
from datetime import datetime

def parse_time(s):
    return datetime.fromisoformat(s.replace("Z", "+00:00"))

open_jobs = {}  # job_id -> (user_id, claimed_at)
windows = []    # (user_id, start, end) -- real processing windows only

for line in sys.stdin:
    m = re.search(r"\{.*\}", line)
    if not m:
        continue
    try:
        rec = json.loads(m.group(0))
    except json.JSONDecodeError:
        continue
    job_id, user_id, msg = rec.get("job_id"), rec.get("user_id"), rec.get("msg")
    if job_id is None or user_id is None:
        continue
    ts = parse_time(rec["time"])

    if msg == "job claimed":
        open_jobs[job_id] = (user_id, ts)
    elif msg in ("job complete", "job failed"):
        opened = open_jobs.pop(job_id, None)
        if opened:
            windows.append((user_id, opened[1], ts))
    elif msg == "user already locked by another worker; requeueing":
        open_jobs.pop(job_id, None)

violations = [
    (windows[i], windows[j])
    for i in range(len(windows))
    for j in range(i + 1, len(windows))
    if windows[i][0] == windows[j][0]
    and windows[i][1] < windows[j][2] and windows[j][1] < windows[i][2]
]

if violations:
    print(f"VIOLATION: same-user jobs overlapped: {violations}")
    sys.exit(1)
print(f"OK: {len(windows)} real processing windows, no same-user overlap")
'

echo
echo "==> done. Tear down with: docker compose down -v"
