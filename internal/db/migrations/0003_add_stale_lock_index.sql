-- idx_jobs_pending only covers Claim's first branch (status='pending').
-- The stale-lock reaper's branch (status='processing' AND locked_at < ...)
-- had no index at all, forcing a full scan of every 'processing' row on
-- each claim attempt. Mirrors idx_jobs_pending's partial-index shape for
-- the same reason: cheap now, and the PRD claims the queue holds to
-- thousands of jobs/sec (§12.5), where an unindexed scan on every claim
-- would matter. Tracked as a deferred item in TASKS.md until now.

CREATE INDEX idx_jobs_stale_processing ON jobs (locked_at) WHERE status = 'processing';
