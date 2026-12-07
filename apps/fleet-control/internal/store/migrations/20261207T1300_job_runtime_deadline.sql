-- Max runtime per job: a fixed deadline set at the first claim, kept across
-- retries. No lease is extended past it, and the sweeper fails the job when
-- it passes. Jobs that already have a claim get their first lease's start
-- plus the default limit of one hour; a job never claimed gets its deadline
-- at its first claim. Active leases are cut to the deadline.
ALTER TABLE runtime_jobs ADD COLUMN deadline_at TIMESTAMPTZ;

UPDATE runtime_jobs j SET deadline_at = COALESCE(f.first_claim, now()) + interval '1 hour'
    FROM runtime_jobs j2
    LEFT JOIN (SELECT job_id, min(created_at) AS first_claim FROM runtime_leases GROUP BY job_id) f ON f.job_id = j2.id
    WHERE j2.id = j.id AND j.attempts > 0 AND j.state IN ('queued', 'leased');

UPDATE runtime_leases l SET expires_at = j.deadline_at
    FROM runtime_jobs j
    WHERE j.id = l.job_id AND l.ended_at IS NULL AND j.deadline_at < l.expires_at;
