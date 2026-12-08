-- #3776 (F154, F155): every AgentProfile has exactly one principal,
-- Delegated («På vegne av person») or Autonomous («På vegne av team»).
-- spec.principal replaces spec.mode with no compatibility (F146): stored
-- specs are rewritten, and pending generations lapse because their content
-- hash no longer matches; the team submits them again.

UPDATE agent_profile_generations SET spec = (spec - 'mode') || '{"principal":"Delegated"}'::jsonb;
UPDATE agent_profile_resources SET pending_generation = NULL WHERE pending_generation IS NOT NULL;

-- When the published principal last changed. A binding approved before it no
-- longer serves, even after the type changes back.
ALTER TABLE agent_profile_resources ADD COLUMN principal_changed_at TIMESTAMPTZ;

-- Team copilot (the operator group) approves the first Autonomous generation
-- of a profile: create, type change, or re-create after revoke.
CREATE TABLE agent_profile_operator_approvals (
    namespace TEXT NOT NULL,
    name TEXT NOT NULL,
    generation INT NOT NULL,
    content_hash TEXT NOT NULL,
    approved_by TEXT NOT NULL,
    approved_by_oid UUID NOT NULL,
    approved_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (namespace, name, generation),
    FOREIGN KEY (namespace, name, generation) REFERENCES agent_profile_generations
);

-- agent_profile_needs_operator is true when publishing generation gen makes
-- the profile Autonomous and it has no live published Autonomous generation.
CREATE FUNCTION agent_profile_needs_operator(ns TEXT, pname TEXT, gen INT) RETURNS boolean AS $$
    SELECT (SELECT spec->>'principal' FROM agent_profile_generations WHERE namespace = ns AND name = pname AND generation = gen) IS DISTINCT FROM 'Delegated'
       AND NOT EXISTS (SELECT 1 FROM agent_profile_resources r JOIN agent_profile_generations g
           ON g.namespace = r.namespace AND g.name = r.name AND g.generation = r.published_generation
           WHERE r.namespace = ns AND r.name = pname AND NOT r.revoked AND g.revoked_at IS NULL AND g.spec->>'principal' = 'Autonomous');
$$ LANGUAGE sql STABLE;

-- Backstop for every publish path, an older replica included: the first
-- Autonomous generation needs team copilot, someone other than the submitter
-- and the team approver. Anything but Delegated counts as Autonomous.
CREATE FUNCTION agent_profile_publish_needs_operator() RETURNS trigger AS $$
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
    -- Every publish path stamps a type change, so bindings approved before it stop serving.
    IF OLD.published_generation IS NOT NULL AND g.spec->>'principal' IS DISTINCT FROM (SELECT spec->>'principal' FROM agent_profile_generations
            WHERE namespace = NEW.namespace AND name = NEW.name AND generation = OLD.published_generation) THEN
        NEW.principal_changed_at := clock_timestamp();
    END IF;
    IF agent_profile_needs_operator(NEW.namespace, NEW.name, NEW.published_generation) AND NOT EXISTS (
            SELECT 1 FROM agent_profile_operator_approvals o
            WHERE o.namespace = g.namespace AND o.name = g.name AND o.generation = g.generation AND o.content_hash = g.spec_hash
              AND o.approved_by_oid IS DISTINCT FROM g.submitted_by_oid AND o.approved_by <> g.submitted_by
              AND NOT EXISTS (SELECT 1 FROM agent_profile_team_approvals t WHERE t.namespace = g.namespace AND t.name = g.name
                  AND t.generation = g.generation AND (t.approved_by_oid = o.approved_by_oid OR t.approved_by = o.approved_by))) THEN
        RAISE EXCEPTION 'agent profile %/% generation % is Autonomous for the first time and has no operator approval', g.namespace, g.name, g.generation
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER agent_profile_publish_needs_operator BEFORE UPDATE OF published_generation ON agent_profile_resources
    FOR EACH ROW EXECUTE FUNCTION agent_profile_publish_needs_operator();

-- A binding generation records its profile's principal at submit (in its
-- content hash). Live uniqueness is per (workload, principal) and per
-- (client id, principal): an app that needs both gets two profiles and two
-- bindings, and the token type picks one.
ALTER TABLE workload_binding_generations ADD COLUMN principal TEXT NOT NULL DEFAULT 'Delegated' CHECK (principal IN ('Delegated', 'Autonomous'));
ALTER TABLE workload_binding_workloads ADD COLUMN principal TEXT NOT NULL DEFAULT 'Delegated' CHECK (principal IN ('Delegated', 'Autonomous'));
DROP INDEX workload_binding_workloads_live_key;
DROP INDEX workload_binding_workloads_live_client;
CREATE UNIQUE INDEX workload_binding_workloads_live_key ON workload_binding_workloads (cluster, workload_namespace, app, principal) WHERE live;
CREATE UNIQUE INDEX workload_binding_workloads_live_client ON workload_binding_workloads (client_id, principal) WHERE live;

-- A binding publishes only for the principal its profile has now.
CREATE OR REPLACE FUNCTION workload_binding_principal_current() RETURNS trigger AS $$
DECLARE
    g workload_binding_generations%ROWTYPE;
    prev workload_binding_generations%ROWTYPE;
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
    -- Submitted before the profile last changed type: its approvals were for the old type.
    IF (current IS NOT NULL AND current IS DISTINCT FROM g.principal) OR (changed IS NOT NULL AND g.created_at <= changed) THEN
        RAISE EXCEPTION 'workload binding %/% generation % was submitted for principal %, its profile is now %', g.namespace, g.name, g.generation, g.principal, current
            USING ERRCODE = 'check_violation', CONSTRAINT = 'workload_binding_principal_current';
    END IF;
    -- A new principal, or a type change of the profile since the live generation was approved, is a widening
    -- even when the workloads narrow.
    SELECT * INTO prev FROM workload_binding_generations WHERE namespace = NEW.namespace AND name = NEW.name AND generation = OLD.published_generation;
    IF OLD.published_generation IS NOT NULL
       AND (g.principal IS DISTINCT FROM prev.principal OR (changed IS NOT NULL AND (prev.approved_at IS NULL OR prev.approved_at <= changed)))
       AND NOT EXISTS (SELECT 1 FROM workload_binding_approvals a
            WHERE a.namespace = g.namespace AND a.name = g.name AND a.generation = g.generation AND a.role = 'team'
              AND a.content_hash = g.spec_hash AND a.approved_by_oid IS DISTINCT FROM g.submitted_by_oid AND a.approved_by <> g.submitted_by) THEN
        RAISE EXCEPTION 'workload binding %/% generation % changes principal without team approval', g.namespace, g.name, g.generation
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER workload_binding_principal_current BEFORE UPDATE OF published_generation ON workload_binding_resources
    FOR EACH ROW EXECUTE FUNCTION workload_binding_principal_current();

-- Every job records the principal it was ordered under; the lease checks it
-- against the profile and the binding. The default only labels rows from
-- before this migration: a wrong label makes a job not live, never more.
ALTER TABLE runtime_jobs ADD COLUMN principal TEXT NOT NULL DEFAULT 'Delegated' CHECK (principal IN ('Delegated', 'Autonomous'));
