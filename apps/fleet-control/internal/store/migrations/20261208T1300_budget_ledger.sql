-- Budget ledger per job (#3572). One row per model call, keyed by the
-- reservation ID the proxy picks, so a retried request cannot charge twice and
-- the proxy's audit rows can be replayed after a restore without double counts.
-- charged is what the call costs the job now: the hold while open, the
-- actual cost once settled, 0 once released. A job's spend is SUM(charged).
CREATE TABLE runtime_budget_reservations (
    reservation_id UUID PRIMARY KEY,
    job_id BIGINT NOT NULL REFERENCES runtime_jobs (id),
    lease_id UUID NOT NULL REFERENCES runtime_leases (id),
    reserved BIGINT NOT NULL CHECK (reserved > 0),
    charged BIGINT NOT NULL CHECK (charged >= 0),
    outcome TEXT CHECK (outcome IN ('settled', 'released')),
    -- The sweeper settled it at the hold; the proxy may still confirm the actual cost once.
    swept BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at TIMESTAMPTZ,
    CHECK ((outcome IS NULL) = (closed_at IS NULL))
);
CREATE INDEX runtime_budget_reservations_job ON runtime_budget_reservations (job_id);
