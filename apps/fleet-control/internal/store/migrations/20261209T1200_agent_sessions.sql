-- AgentSession and AgentRun replace AgentJob (F146). No backward compatibility before
-- the pilot (F162): job data is dropped, not migrated.
DROP TABLE runtime_orderer_tokens;
DROP TABLE runtime_budget_reservations;
DROP TABLE runtime_leases;
DROP TABLE runtime_jobs;

CREATE TABLE agent_sessions (
    uid UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    namespace TEXT NOT NULL,
    name TEXT NOT NULL,
    profile_namespace TEXT NOT NULL,
    profile_name TEXT NOT NULL,
    profile_generation BIGINT NOT NULL,
    execution TEXT NOT NULL DEFAULT 'Sandbox' CHECK (execution IN ('Sandbox', 'Direct')),
    -- Content: nulled by retention (lane 2).
    title TEXT,
    message JSONB,
    created_by JSONB NOT NULL,
    orderer JSONB NOT NULL,
    -- Person behind a Delegated session; NULL for Autonomous (F154).
    person_oid TEXT,
    trace_id TEXT NOT NULL CHECK (trace_id ~ '^[0-9a-f]{32}$'),
    -- Set only by fleet-control; budget limits are looked up by it (Production only in stage 1).
    purpose TEXT NOT NULL DEFAULT 'Production' CHECK (purpose IN ('Production', 'Test')),
    last_event_id BIGINT NOT NULL DEFAULT 0,
    runs INT NOT NULL DEFAULT 0,
    idle_expires_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    closed_at TIMESTAMPTZ,
    closed_reason TEXT CHECK (closed_reason IN ('Completed', 'Cancelled', 'Killed', 'KillSwitch',
        'IdleExpired', 'LifetimeExpired', 'BudgetExceeded', 'ProfileRevoked', 'ProfileChanged')),
    stopped_by JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (namespace, name),
    CHECK ((closed_at IS NULL) = (closed_reason IS NULL))
);

CREATE TABLE agent_runs (
    uid UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    session_uid UUID NOT NULL REFERENCES agent_sessions (uid),
    n INT NOT NULL,
    trigger TEXT NOT NULL CHECK (trigger IN ('Create', 'Message', 'Decision')),
    input_request UUID,
    profile_generation BIGINT NOT NULL,
    state TEXT NOT NULL DEFAULT 'Queued' CHECK (state IN ('Queued', 'Running', 'Succeeded', 'Failed', 'Killed')),
    reason TEXT,
    message TEXT,
    deadline TIMESTAMPTZ NOT NULL,
    mcp_until TIMESTAMPTZ,
    mcp_reason TEXT,
    budget_used_micro_usd BIGINT NOT NULL DEFAULT 0 CHECK (budget_used_micro_usd >= 0),
    stopped_by JSONB,
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (session_uid, n)
);
-- At most one live run per session.
CREATE UNIQUE INDEX agent_runs_one_live ON agent_runs (session_uid) WHERE state IN ('Queued', 'Running');

CREATE TABLE run_leases (
    lease_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    run_uid UUID NOT NULL REFERENCES agent_runs (uid),
    runtime TEXT NOT NULL,
    claim_token TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    ended_at TIMESTAMPTZ,
    cancel_delivered_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (runtime, claim_token)
);
-- A run is never retried, so it gets one lease for life.
CREATE UNIQUE INDEX run_leases_one_per_run ON run_leases (run_uid);

-- Person token per run, sealed with AAD (runUID, oid). Deleted when the run ends.
CREATE TABLE run_tokens (
    run_uid UUID PRIMARY KEY REFERENCES agent_runs (uid),
    oid TEXT NOT NULL,
    sealed BYTEA NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE run_budget_reservations (
    run_uid UUID PRIMARY KEY REFERENCES agent_runs (uid),
    session_uid UUID NOT NULL REFERENCES agent_sessions (uid),
    lease_id UUID NOT NULL,
    reserved_micro_usd BIGINT NOT NULL CHECK (reserved_micro_usd > 0),
    settled_micro_usd BIGINT CHECK (settled_micro_usd >= 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at TIMESTAMPTZ,
    CHECK ((closed_at IS NULL) = (settled_micro_usd IS NULL))
);
-- One row per model call the Vertex proxy holds against its run's reservation.
CREATE TABLE run_budget_calls (
    id UUID PRIMARY KEY,
    run_uid UUID NOT NULL REFERENCES run_budget_reservations (run_uid),
    lease_id UUID NOT NULL,
    reserved_micro_usd BIGINT NOT NULL CHECK (reserved_micro_usd > 0),
    charged_micro_usd BIGINT NOT NULL CHECK (charged_micro_usd >= 0),
    outcome TEXT CHECK (outcome IN ('settled', 'released')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at TIMESTAMPTZ
);
CREATE INDEX run_budget_calls_run ON run_budget_calls (run_uid);
CREATE INDEX run_budget_reservations_session ON run_budget_reservations (session_uid);

-- Hook for lane 3 (approval); empty in stage 1 until decision/consume land.
CREATE TABLE agent_input_requests (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    session_uid UUID NOT NULL REFERENCES agent_sessions (uid),
    run_uid UUID NOT NULL REFERENCES agent_runs (uid),
    state TEXT NOT NULL DEFAULT 'Pending' CHECK (state IN ('Pending', 'Approved', 'Rejected', 'Used', 'Expired')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- 14.3: at most one pending request per run.
CREATE UNIQUE INDEX agent_input_requests_one_pending ON agent_input_requests (run_uid) WHERE state = 'Pending';

ALTER TABLE audit_events
    ADD COLUMN session_uid UUID,
    ADD COLUMN run_uid UUID,
    ADD COLUMN trace_id TEXT;
