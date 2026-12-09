-- F180/F181: no approval inside the team. A member of the team creates a
-- RepositoryBinding, publishes a WorkloadBinding and widens an AgentProfile
-- alone; every change is audited and queued as a notice (notice_outbox).
-- Team copilot still approves a new app or client id, a WorkloadBinding's
-- switch to Autonomous and the first Autonomous profile, never the submitter.
-- The owner team of another team's MCP server still grants access to it.

-- Old replicas wait here, so nothing pending is written between the sweep
-- below and the new triggers.
LOCK TABLE repository_bindings, workload_binding_resources, agent_profile_resources IN EXCLUSIVE MODE;

ALTER TABLE repository_bindings DROP CONSTRAINT repository_bindings_four_eyes;

-- The team role is gone (F180). No rows in dev or prod on 2026-12-08; any left are dropped, and new ones refused.
LOCK TABLE workload_binding_approvals, agent_profile_operator_approvals IN EXCLUSIVE MODE;
DELETE FROM workload_binding_approvals WHERE role <> 'operator';
ALTER TABLE workload_binding_approvals DROP CONSTRAINT workload_binding_approvals_role_check;
ALTER TABLE workload_binding_approvals ADD CONSTRAINT workload_binding_approvals_role_check CHECK (role = 'operator');

-- F181, fail closed: an operator approval by the generation's submitter never counts, so it is dropped and refused.
DELETE FROM workload_binding_approvals a USING workload_binding_generations g
    WHERE g.namespace = a.namespace AND g.name = a.name AND g.generation = a.generation
      AND (a.approved_by_oid = g.submitted_by_oid OR a.approved_by = g.submitted_by);
DELETE FROM agent_profile_operator_approvals a USING agent_profile_generations g
    WHERE g.namespace = a.namespace AND g.name = a.name AND g.generation = a.generation
      AND (a.approved_by_oid = g.submitted_by_oid OR a.approved_by = g.submitted_by);

CREATE FUNCTION operator_approval_not_submitter() RETURNS trigger AS $$
DECLARE
    sub TEXT;
    sub_oid UUID;
BEGIN
    IF TG_TABLE_NAME = 'workload_binding_approvals' THEN
        SELECT submitted_by, submitted_by_oid INTO sub, sub_oid FROM workload_binding_generations
            WHERE namespace = NEW.namespace AND name = NEW.name AND generation = NEW.generation;
    ELSE
        SELECT submitted_by, submitted_by_oid INTO sub, sub_oid FROM agent_profile_generations
            WHERE namespace = NEW.namespace AND name = NEW.name AND generation = NEW.generation;
    END IF;
    IF NEW.approved_by_oid = sub_oid OR NEW.approved_by = sub THEN
        RAISE EXCEPTION '%/% generation %: the submitter cannot approve as team copilot', NEW.namespace, NEW.name, NEW.generation
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER workload_binding_approvals_not_submitter BEFORE INSERT OR UPDATE ON workload_binding_approvals
    FOR EACH ROW EXECUTE FUNCTION operator_approval_not_submitter();
CREATE TRIGGER agent_profile_operator_approvals_not_submitter BEFORE INSERT OR UPDATE ON agent_profile_operator_approvals
    FOR EACH ROW EXECUTE FUNCTION operator_approval_not_submitter();

DROP TRIGGER agent_profile_publish_needs_team ON agent_profile_resources;
DROP FUNCTION agent_profile_publish_needs_team();

-- workload_binding_needs_operator is true when generation gen of a binding
-- needs team copilot: a workload or client id that is not live anywhere, or a
-- switch of the published binding to Autonomous. It locks every workload in
-- sorted order (workload_binding_known), without stopping early.
CREATE FUNCTION workload_binding_needs_operator(ns TEXT, bname TEXT, gen INT) RETURNS boolean AS $$
DECLARE
    w RECORD;
    unknown BOOLEAN := false;
BEGIN
    FOR w IN SELECT cluster, workload_namespace, app, client_id FROM workload_binding_workloads
            WHERE namespace = ns AND name = bname AND generation = gen ORDER BY cluster, workload_namespace, app LOOP
        IF NOT workload_binding_known(w.cluster, w.workload_namespace, w.app, w.client_id) THEN
            unknown := true;
        END IF;
    END LOOP;
    -- Autonomous needs team copilot unless this binding's published generation already is: a workload known
    -- through a Delegated binding does not carry over to a new Autonomous one.
    RETURN unknown OR EXISTS (SELECT 1 FROM workload_binding_generations g
        JOIN workload_binding_resources r ON r.namespace = g.namespace AND r.name = g.name
        LEFT JOIN workload_binding_generations p ON p.namespace = r.namespace AND p.name = r.name AND p.generation = r.published_generation AND NOT r.revoked
        WHERE g.namespace = ns AND g.name = bname AND g.generation = gen AND g.principal = 'Autonomous' AND p.principal IS DISTINCT FROM 'Autonomous');
END;
$$ LANGUAGE plpgsql;

-- Backstop for every publish path: team copilot approves what needs it, not
-- the submitter. Nothing else needs an approval.
CREATE OR REPLACE FUNCTION workload_binding_publish_guard() RETURNS trigger AS $$
DECLARE
    g workload_binding_generations%ROWTYPE;
BEGIN
    IF NEW.published_generation IS NULL OR NEW.published_generation IS NOT DISTINCT FROM OLD.published_generation THEN
        RETURN NEW;
    END IF;
    SELECT * INTO g FROM workload_binding_generations
        WHERE namespace = NEW.namespace AND name = NEW.name AND generation = NEW.published_generation;
    IF workload_binding_needs_operator(g.namespace, g.name, g.generation) AND NOT EXISTS (SELECT 1 FROM workload_binding_approvals a
            WHERE a.namespace = g.namespace AND a.name = g.name AND a.generation = g.generation AND a.role = 'operator'
              AND a.content_hash = g.spec_hash AND a.approved_by_oid IS DISTINCT FROM g.submitted_by_oid AND a.approved_by <> g.submitted_by) THEN
        RAISE EXCEPTION 'workload binding %/% generation % needs operator approval', g.namespace, g.name, g.generation
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- 20261209T0200 without the team approval of a principal change; the switch to
-- Autonomous is in workload_binding_needs_operator.
CREATE OR REPLACE FUNCTION workload_binding_principal_current() RETURNS trigger AS $$
DECLARE
    g workload_binding_generations%ROWTYPE;
    current TEXT;
    changed TIMESTAMPTZ;
BEGIN
    IF NEW.published_generation IS NULL OR NEW.published_generation IS NOT DISTINCT FROM OLD.published_generation THEN
        RETURN NEW;
    END IF;
    SELECT * INTO g FROM workload_binding_generations WHERE namespace = NEW.namespace AND name = NEW.name AND generation = NEW.published_generation;
    -- FOR SHARE: a profile publish waits for this publish, or this one sees it.
    SELECT pg.spec->>'principal', pr.principal_changed_at INTO current, changed FROM agent_profile_resources pr LEFT JOIN agent_profile_generations pg
        ON pg.namespace = pr.namespace AND pg.name = pr.name AND pg.generation = pr.published_generation AND NOT pr.revoked AND pg.revoked_at IS NULL
        WHERE pr.namespace = g.namespace AND pr.name = g.spec->'profileRef'->>'name'
        FOR SHARE OF pr;
    IF (current IS NOT NULL AND current IS DISTINCT FROM g.principal) OR (changed IS NOT NULL AND g.created_at <= changed) THEN
        RAISE EXCEPTION 'workload binding %/% generation % was submitted for principal %, its profile is now %', g.namespace, g.name, g.generation, g.principal, current
            USING ERRCODE = 'check_violation', CONSTRAINT = 'workload_binding_principal_current';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- 20261209T0430 without the team approver: the operator approval of a first
-- Autonomous generation comes from neither the submitter nor a grantor.
CREATE OR REPLACE FUNCTION agent_profile_publish_needs_operator() RETURNS trigger AS $$
DECLARE
    g agent_profile_generations%ROWTYPE;
BEGIN
    IF NEW.published_generation IS NULL OR NEW.published_generation IS NOT DISTINCT FROM OLD.published_generation THEN
        RETURN NEW;
    END IF;
    SELECT * INTO g FROM agent_profile_generations WHERE namespace = NEW.namespace AND name = NEW.name AND generation = NEW.published_generation;
    IF (g.spec->>'principal') IS NULL OR g.spec->>'principal' NOT IN ('Delegated', 'Autonomous') THEN
        RAISE EXCEPTION 'agent profile %/% generation % has no known principal', g.namespace, g.name, g.generation
            USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.published_generation IS NOT NULL AND g.spec->>'principal' IS DISTINCT FROM (SELECT spec->>'principal' FROM agent_profile_generations
            WHERE namespace = NEW.namespace AND name = NEW.name AND generation = OLD.published_generation) THEN
        NEW.principal_changed_at := clock_timestamp();
    END IF;
    IF agent_profile_needs_operator(NEW.namespace, NEW.name, NEW.published_generation) AND NOT EXISTS (
            SELECT 1 FROM agent_profile_operator_approvals o
            WHERE o.namespace = g.namespace AND o.name = g.name AND o.generation = g.generation AND o.content_hash = g.spec_hash
              AND o.approved_by_oid IS DISTINCT FROM g.submitted_by_oid AND o.approved_by <> g.submitted_by
              AND NOT EXISTS (SELECT 1 FROM agent_profile_grants a WHERE a.namespace = g.namespace AND a.name = g.name
                  AND a.generation = g.generation AND (a.granted_by_oid = o.approved_by_oid OR a.granted_by = o.approved_by))) THEN
        RAISE EXCEPTION 'agent profile %/% generation % is Autonomous for the first time and has no operator approval', g.namespace, g.name, g.generation
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- F181: no self-approval of an MCP server, by the platform team or in dev.
-- Rows self-approved before this stay as they are.
CREATE FUNCTION server_versions_no_self_approval() RETURNS trigger AS $$
BEGIN
    IF NEW.self_approved AND (TG_OP = 'INSERT' OR OLD.self_approved IS NOT TRUE) THEN
        RAISE EXCEPTION 'server %/% version %: nobody approves their own submission', NEW.namespace, NEW.name, NEW.version
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER server_versions_no_self_approval BEFORE INSERT OR UPDATE OF self_approved ON server_versions
    FOR EACH ROW EXECUTE FUNCTION server_versions_no_self_approval();

-- One row per notice to the team. delivered_at is here because audit_events
-- is append-only; delivery adds its own audit row (notice_delivered).
-- generation and role are the committed publish, never read again later.
CREATE TABLE notice_outbox (
    id BIGSERIAL PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('RepositoryBinding', 'WorkloadBinding', 'AgentProfile')),
    namespace TEXT NOT NULL,
    name TEXT NOT NULL,
    generation INT NOT NULL,
    change TEXT NOT NULL CHECK (change IN ('created', 'published', 'widened', 'revoked')),
    role TEXT NOT NULL CHECK (role IN ('team-self', 'operator', 'grant', 'owner')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    attempts INT NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    delivered_at TIMESTAMPTZ
);
CREATE INDEX notice_outbox_due ON notice_outbox (next_attempt_at) WHERE delivered_at IS NULL;

-- Pending objects nobody can approve any more (F162): close what waited only
-- for the team, from the rows, never from a status reason.
DO $$
DECLARE
    r RECORD;
    ap agent_profile_generations%ROWTYPE;
    missing_cross BOOLEAN;
    missing_own BOOLEAN;
    needs_op BOOLEAN;
BEGIN
    FOR r IN SELECT namespace, name, generation FROM repository_bindings
            WHERE revoked_at IS NULL AND approved_by_oid IS NULL ORDER BY namespace, name LOOP
        UPDATE repository_bindings SET revoked_at = clock_timestamp(), revoked_by = 'fleet-control', revoked_reason = 'F162 drop-team-approval',
            resource_version = resource_version + 1 WHERE namespace = r.namespace AND name = r.name;
        INSERT INTO audit_events (actor, actor_kind, action, resource_kind, namespace, name, version, generation, detail)
            VALUES ('fleet-control', 'System', 'repository_binding_revoked', 'RepositoryBinding', r.namespace, r.name, r.generation, r.generation,
                '{"reason": "F162 drop-team-approval", "by": "system"}');
    END LOOP;

    FOR r IN SELECT b.namespace, b.name, b.pending_generation AS gen, g.spec_hash, g.submitted_by, g.submitted_by_oid
            FROM workload_binding_resources b JOIN workload_binding_generations g
            ON g.namespace = b.namespace AND g.name = b.name AND g.generation = b.pending_generation
            ORDER BY b.namespace, b.name LOOP
        IF workload_binding_needs_operator(r.namespace, r.name, r.gen) AND NOT EXISTS (SELECT 1 FROM workload_binding_approvals a
                WHERE a.namespace = r.namespace AND a.name = r.name AND a.generation = r.gen AND a.role = 'operator'
                  AND a.content_hash = r.spec_hash AND a.approved_by_oid IS DISTINCT FROM r.submitted_by_oid AND a.approved_by <> r.submitted_by) THEN
            CONTINUE; -- waits for team copilot
        END IF;
        UPDATE workload_binding_resources SET pending_generation = NULL WHERE namespace = r.namespace AND name = r.name;
        INSERT INTO audit_events (actor, actor_kind, action, resource_kind, namespace, name, version, generation, detail)
            VALUES ('fleet-control', 'System', 'pending_closed', 'WorkloadBinding', r.namespace, r.name, r.gen, r.gen, '{"reason": "F162 drop-team-approval"}');
    END LOOP;

    FOR r IN SELECT namespace, name, pending_generation AS gen FROM agent_profile_resources
            WHERE pending_generation IS NOT NULL ORDER BY namespace, name LOOP
        SELECT * INTO ap FROM agent_profile_generations WHERE namespace = r.namespace AND name = r.name AND generation = r.gen;
        SELECT COALESCE(bool_or(s.ns <> r.namespace), false), COALESCE(bool_or(s.ns = r.namespace), false) INTO missing_cross, missing_own
            FROM (SELECT x->'serverRef'->>'namespace' AS ns, (x->'serverRef'->>'namespace') || '/' || (x->'serverRef'->>'name') AS k
                  FROM jsonb_array_elements(COALESCE(ap.spec->'grants', '[]'::jsonb)) x) s
            WHERE NOT EXISTS (SELECT 1 FROM agent_profile_grants a WHERE a.namespace = r.namespace AND a.name = r.name AND a.generation = r.gen AND a.server = s.k);
        needs_op := agent_profile_needs_operator(r.namespace, r.name, r.gen) AND NOT EXISTS (SELECT 1 FROM agent_profile_operator_approvals o
            WHERE o.namespace = r.namespace AND o.name = r.name AND o.generation = r.gen AND o.content_hash = ap.spec_hash
              AND o.approved_by_oid IS DISTINCT FROM ap.submitted_by_oid AND o.approved_by <> ap.submitted_by);
        IF (missing_cross OR needs_op) AND (NOT missing_own OR (ap.submitted_by_kind = 'User' AND ap.submitted_by_oid IS NOT NULL)) THEN
            -- Still waits for a grant or team copilot: its own team's grants are given at submit now.
            INSERT INTO agent_profile_grants (namespace, name, generation, server, content_hash, granted_by, granted_by_kind, granted_by_oid, granted_at)
                SELECT r.namespace, r.name, r.gen, k, ap.grant_hashes->>k, ap.submitted_by, 'User', ap.submitted_by_oid, ap.created_at
                FROM (SELECT (x->'serverRef'->>'namespace') || '/' || (x->'serverRef'->>'name') AS k
                      FROM jsonb_array_elements(COALESCE(ap.spec->'grants', '[]'::jsonb)) x WHERE x->'serverRef'->>'namespace' = r.namespace) s
                ON CONFLICT DO NOTHING;
            CONTINUE;
        END IF;
        UPDATE agent_profile_resources SET pending_generation = NULL WHERE namespace = r.namespace AND name = r.name;
        UPDATE agent_profile_grants SET lapsed_at = now()
            WHERE namespace = r.namespace AND name = r.name AND generation = r.gen AND revoked_at IS NULL AND lapsed_at IS NULL;
        INSERT INTO audit_events (actor, actor_kind, action, resource_kind, namespace, name, version, generation, detail)
            VALUES ('fleet-control', 'System', 'pending_closed', 'AgentProfile', r.namespace, r.name, r.gen, r.gen, '{"reason": "F162 drop-team-approval"}');
    END LOOP;
END;
$$;
