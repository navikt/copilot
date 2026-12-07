-- Max runtime per job: a fixed deadline set at the first claim, kept across
-- retries. Heartbeats never extend a lease past it, and the sweeper fails the
-- job when it passes. Jobs that already have a claim get first claim (from
-- the audit trail, else now) plus the default limit of one hour; a job never
-- claimed gets its deadline at its first claim.
ALTER TABLE runtime_jobs ADD COLUMN deadline_at TIMESTAMPTZ;

UPDATE runtime_jobs j SET deadline_at = COALESCE(
        (SELECT min(a.at) FROM audit_events a WHERE a.action = 'job_claimed' AND a.namespace = j.team AND a.name = 'job/' || j.id),
        now()) + interval '1 hour'
    WHERE j.attempts > 0 AND j.state IN ('queued', 'leased');
