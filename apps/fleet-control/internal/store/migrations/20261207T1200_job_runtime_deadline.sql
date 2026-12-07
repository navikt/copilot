-- Max runtime per job: a fixed deadline set at the first claim, kept across
-- retries. No lease is extended past it, and the sweeper fails the job when
-- it passes. Jobs that already have a claim get their first lease's start
-- plus the default limit of one hour; a job never claimed gets its deadline
-- at its first claim. Active leases are cut to the deadline.
ALTER TABLE runtime_jobs ADD COLUMN deadline_at TIMESTAMPTZ;

UPDATE runtime_jobs j SET deadline_at = COALESCE(
        (SELECT min(l.created_at) FROM runtime_leases l WHERE l.job_id = j.id),
        now()) + interval '1 hour'
    WHERE j.attempts > 0 AND j.state IN ('queued', 'leased');

UPDATE runtime_leases l SET expires_at = j.deadline_at
    FROM runtime_jobs j
    WHERE j.id = l.job_id AND l.ended_at IS NULL AND j.deadline_at < l.expires_at;
