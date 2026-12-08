-- #3756: which Nais workloads may order with a profile moves out of
-- AgentProfile into WorkloadBinding. AgentProfile says what, WorkloadBinding
-- says who. No compatibility (F146): profile identities are dropped, and every
-- app is down until its team applies a binding and it is approved.

DROP TRIGGER agent_profile_publish_needs_app ON agent_profile_resources;
DROP FUNCTION agent_profile_publish_needs_app();
DROP TRIGGER agent_profile_client_fixed ON agent_profile_generations;
DROP FUNCTION agent_profile_client_fixed();
DROP FUNCTION agent_profile_app_known(TEXT, TEXT, TEXT, TEXT, INT);
DROP TABLE agent_profile_app_approvals;
ALTER TABLE agent_profile_resources DROP COLUMN published_client_id;
ALTER TABLE agent_profile_generations
    DROP CONSTRAINT agent_profile_generations_identity_pair,
    DROP CONSTRAINT agent_profile_generations_identity_present,
    DROP COLUMN entra_client_id,
    DROP COLUMN identity_verified_at,
    DROP COLUMN identity_issuer,
    DROP COLUMN identity_subject;

-- An app's job from before the binding can never be live again: stop it.
UPDATE runtime_jobs SET command = 'cancel', state = CASE WHEN state = 'queued' THEN 'cancelled' ELSE state END, updated_at = now()
    WHERE orderer_client_id <> '' AND state IN ('queued', 'leased');

CREATE TABLE workload_binding_resources (
    namespace TEXT NOT NULL CHECK (namespace ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    name TEXT NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    uid UUID NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    resource_version BIGINT NOT NULL DEFAULT nextval('fleet_resource_version'),
    labels JSONB NOT NULL DEFAULT '{}',
    annotations JSONB NOT NULL DEFAULT '{}',
    published_generation INT,
    pending_generation INT,
    revoked BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (namespace, name)
);

CREATE TRIGGER workload_binding_resources_resource_version BEFORE UPDATE ON workload_binding_resources
    FOR EACH ROW EXECUTE FUNCTION fleet_bump_resource_version();

-- spec_hash covers the spec and the client ids fleet-control resolved for it,
-- so an approver approves the exact client ids. widening is set at submit:
-- false only when the generation narrows the published one.
CREATE TABLE workload_binding_generations (
    namespace TEXT NOT NULL,
    name TEXT NOT NULL,
    generation INT NOT NULL CHECK (generation > 0),
    spec JSONB NOT NULL,
    spec_hash TEXT NOT NULL,
    widening BOOLEAN NOT NULL,
    submitted_by TEXT NOT NULL,
    submitted_by_kind TEXT NOT NULL CHECK (submitted_by_kind IN ('User', 'Application', 'System')),
    submitted_by_oid UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    approved_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    PRIMARY KEY (namespace, name, generation),
    FOREIGN KEY (namespace, name) REFERENCES workload_binding_resources (namespace, name)
);

-- One row per workload and generation. live is true only for the published,
-- unrevoked generation, so the partial indexes give one live binding per
-- workload and per client id: an azp resolves to one profile.
CREATE TABLE workload_binding_workloads (
    namespace TEXT NOT NULL,
    name TEXT NOT NULL,
    generation INT NOT NULL,
    cluster TEXT NOT NULL CHECK (cluster ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    workload_namespace TEXT NOT NULL CHECK (workload_namespace = namespace),
    app TEXT NOT NULL CHECK (app ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    client_id UUID NOT NULL,
    verified_at TIMESTAMPTZ NOT NULL,
    live BOOLEAN NOT NULL DEFAULT false,
    PRIMARY KEY (namespace, name, generation, cluster, app),
    FOREIGN KEY (namespace, name, generation) REFERENCES workload_binding_generations
);
CREATE UNIQUE INDEX workload_binding_workloads_live_key ON workload_binding_workloads (cluster, workload_namespace, app) WHERE live;
CREATE UNIQUE INDEX workload_binding_workloads_live_client ON workload_binding_workloads (client_id) WHERE live;

-- role team: another member of the binding's team. role operator: the
-- operator group, for a workload or client id that is not live anywhere.
-- One person fills one role per generation.
CREATE TABLE workload_binding_approvals (
    namespace TEXT NOT NULL,
    name TEXT NOT NULL,
    generation INT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('team', 'operator')),
    content_hash TEXT NOT NULL,
    approved_by TEXT NOT NULL,
    approved_by_oid UUID NOT NULL,
    approved_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (namespace, name, generation, role),
    UNIQUE (namespace, name, generation, approved_by),
    UNIQUE (namespace, name, generation, approved_by_oid),
    FOREIGN KEY (namespace, name, generation) REFERENCES workload_binding_generations
);

-- workload_binding_known is true when (cluster, ns, app) is live with client
-- id cid in any binding. It takes the workload's lock first, so two first
-- bindings for one workload are decided one after the other; callers lock
-- several workloads in sorted order.
CREATE FUNCTION workload_binding_known(cluster TEXT, ns TEXT, app TEXT, cid UUID) RETURNS boolean AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('fleet-workload:' || cluster || ':' || ns || ':' || app, 0));
    RETURN EXISTS (SELECT 1 FROM workload_binding_workloads w
        WHERE w.live AND w.cluster = $1 AND w.workload_namespace = $2 AND w.app = $3 AND w.client_id = $4);
END;
$$ LANGUAGE plpgsql;

-- Backstop for every publish path: a widening generation needs the team, and
-- a workload or client id that is not live anywhere also needs the operator
-- group, neither of them the submitter, and not the same person twice.
CREATE FUNCTION workload_binding_publish_guard() RETURNS trigger AS $$
DECLARE
    g workload_binding_generations%ROWTYPE;
    w RECORD;
    needs_operator BOOLEAN := false;
    prev workload_binding_generations%ROWTYPE;
    widening BOOLEAN;
BEGIN
    IF NEW.published_generation IS NULL OR NEW.published_generation IS NOT DISTINCT FROM OLD.published_generation THEN
        RETURN NEW;
    END IF;
    SELECT * INTO g FROM workload_binding_generations
        WHERE namespace = NEW.namespace AND name = NEW.name AND generation = NEW.published_generation;
    -- Widening is decided here too, never taken from the writer: anything but a
    -- narrowing of the live generation (same profile, tokens not turned on,
    -- every workload and client id already in it) needs the team.
    SELECT * INTO prev FROM workload_binding_generations
        WHERE namespace = NEW.namespace AND name = NEW.name AND generation = OLD.published_generation;
    widening := g.widening OR OLD.published_generation IS NULL OR OLD.revoked OR prev.revoked_at IS NOT NULL
        OR (g.spec->'profileRef') IS DISTINCT FROM (prev.spec->'profileRef')
        OR (COALESCE((g.spec->>'allowApplicationTokens')::boolean, false) AND NOT COALESCE((prev.spec->>'allowApplicationTokens')::boolean, false))
        OR EXISTS (SELECT 1 FROM workload_binding_workloads n WHERE n.namespace = g.namespace AND n.name = g.name AND n.generation = g.generation
            AND NOT EXISTS (SELECT 1 FROM workload_binding_workloads o WHERE o.namespace = prev.namespace AND o.name = prev.name AND o.generation = prev.generation
                AND o.cluster = n.cluster AND o.app = n.app AND o.client_id = n.client_id));
    FOR w IN SELECT cluster, workload_namespace, app, client_id FROM workload_binding_workloads
            WHERE namespace = g.namespace AND name = g.name AND generation = g.generation ORDER BY cluster, workload_namespace, app LOOP
        IF NOT workload_binding_known(w.cluster, w.workload_namespace, w.app, w.client_id) THEN
            needs_operator := true;
        END IF;
    END LOOP;
    IF (widening OR needs_operator) AND NOT EXISTS (SELECT 1 FROM workload_binding_approvals a
            WHERE a.namespace = g.namespace AND a.name = g.name AND a.generation = g.generation AND a.role = 'team'
              AND a.content_hash = g.spec_hash AND a.approved_by_oid IS DISTINCT FROM g.submitted_by_oid AND a.approved_by <> g.submitted_by) THEN
        RAISE EXCEPTION 'workload binding %/% generation % has no team approval', g.namespace, g.name, g.generation
            USING ERRCODE = 'check_violation';
    END IF;
    IF needs_operator AND NOT EXISTS (SELECT 1 FROM workload_binding_approvals a
            WHERE a.namespace = g.namespace AND a.name = g.name AND a.generation = g.generation AND a.role = 'operator'
              AND a.content_hash = g.spec_hash AND a.approved_by_oid IS DISTINCT FROM g.submitted_by_oid AND a.approved_by <> g.submitted_by) THEN
        RAISE EXCEPTION 'workload binding %/% generation % has a new workload without operator approval', g.namespace, g.name, g.generation
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER workload_binding_publish_guard BEFORE UPDATE OF published_generation ON workload_binding_resources
    FOR EACH ROW EXECUTE FUNCTION workload_binding_publish_guard();

-- An app's job records the binding and the client id it was ordered with;
-- all NULL for a person's job from my-copilot.
ALTER TABLE runtime_jobs
    ADD COLUMN workload_binding_uid UUID,
    ADD COLUMN workload_binding_generation INT,
    ADD COLUMN workload_client_id UUID;
