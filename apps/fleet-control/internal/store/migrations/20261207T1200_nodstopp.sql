-- Nødstopp detector state (#2686). The detector writes only these tables.
-- Additive; older binaries ignore them.
CREATE TABLE nodstopp_checkpoints (
    criterion TEXT PRIMARY KEY,
    -- Database time the last successful read started; the next read starts here minus an overlap.
    -- NULL until the first success.
    checked_at TIMESTAMPTZ,
    -- Where reading starts before the first success: set once, on the first attempt.
    first_from TIMESTAMPTZ NOT NULL
);

-- One row per piece of evidence. It stays active until an operator sets acked_at.
CREATE TABLE nodstopp_signals (
    criterion TEXT NOT NULL,
    ref TEXT NOT NULL,
    team TEXT NOT NULL,
    seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    acked_at TIMESTAMPTZ,
    acked_by TEXT,
    PRIMARY KEY (criterion, ref)
);

-- lease_not_expiring also reads leases ended since its checkpoint.
CREATE INDEX runtime_leases_ended_at ON runtime_leases (ended_at) WHERE ended_at IS NOT NULL;
