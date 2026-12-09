-- The public agentøkt routes (#3812 PR2): who may read content, which app started the
-- agentøkt, the approval binding of an input request, and the stored event stream.
ALTER TABLE agent_sessions
    -- Autonomous (person_oid NULL) only, copied from the profile at create (F177); NULL reads as Team.
    ADD COLUMN visibility TEXT CHECK (visibility IN ('Team', 'ApproverOnly')),
    -- azp of the token that created the agentøkt: content of a Delegated agentøkt is for the person through this app only.
    ADD COLUMN created_by_azp TEXT NOT NULL DEFAULT '',
    -- The app's WorkloadBinding when an app started it; NULL through /fleet.
    ADD COLUMN binding_namespace TEXT,
    ADD COLUMN binding_name TEXT;
CREATE INDEX agent_sessions_binding ON agent_sessions (binding_namespace, binding_name) WHERE binding_name IS NOT NULL;

-- Empty until the gateway's consume lands (lane 3), so NOT NULL needs no default.
ALTER TABLE agent_input_requests
    ADD COLUMN profile_generation BIGINT NOT NULL,
    ADD COLUMN arguments_hash TEXT NOT NULL CHECK (arguments_hash ~ '^[0-9a-f]{64}$'),
    -- Stored when the request is made, so the rule does not change underway (part 5).
    ADD COLUMN approver_policy TEXT NOT NULL CHECK (approver_policy IN ('SessionPrincipal', 'ProfileTeam')),
    ADD COLUMN tool TEXT NOT NULL,
    ADD COLUMN arguments JSONB NOT NULL,
    ADD COLUMN decision TEXT CHECK (decision IN ('Approve', 'Reject')),
    ADD COLUMN decision_reason TEXT,
    ADD COLUMN decided_by JSONB,
    ADD COLUMN decided_at TIMESTAMPTZ,
    ADD COLUMN approved_for_run UUID REFERENCES agent_runs (uid);

-- Events in order per agentøkt (part 3); ids come from agent_sessions.last_event_id.
CREATE TABLE agent_session_events (
    session_uid UUID NOT NULL REFERENCES agent_sessions (uid),
    id BIGINT NOT NULL CHECK (id > 0),
    run_uid UUID REFERENCES agent_runs (uid),
    type TEXT NOT NULL,
    source TEXT NOT NULL CHECK (source IN ('Fleet', 'Harness')),
    data JSONB NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (session_uid, id)
);
