-- #3715 (design part 9 B3): approval hardening.

-- S1: the operator group approves the first verified client id per
-- (cluster, namespace, app), not the app name. An app is known for (pname,
-- gen) only when that generation has a verified client id and another live
-- generation (published, not revoked, not expired, not blocked) for the same
-- app has the same verified client id. Revoked or expired history does not
-- count, and an unverified generation is never known (cid NULL matches no row).
CREATE OR REPLACE FUNCTION agent_profile_app_known(ns TEXT, cluster TEXT, app TEXT, pname TEXT, gen INT) RETURNS boolean AS $$
DECLARE
    cid UUID;
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('fleet-app:' || ns || ':' || cluster || ':' || app, 0));
    SELECT entra_client_id INTO cid FROM agent_profile_generations
        WHERE namespace = ns AND name = pname AND generation = gen AND identity_verified_at IS NOT NULL;
    RETURN EXISTS (SELECT 1 FROM agent_profile_resources r JOIN agent_profile_generations g
            ON g.namespace = r.namespace AND g.name = r.name AND g.generation = r.published_generation
        WHERE r.namespace = ns AND r.revoked IS FALSE AND r.published_client_id = cid
          AND g.entra_client_id = cid AND g.identity_verified_at IS NOT NULL
          AND g.spec->'identity'->>'cluster' = cluster AND g.spec->'identity'->>'app' = app
          AND g.approved_at IS NOT NULL AND g.expires_at > now() AND g.revoked_at IS NULL AND g.blocked IS FALSE
          AND NOT (g.name = pname AND g.generation = gen));
END;
$$ LANGUAGE plpgsql;

-- S1: a published generation keeps the client id it was verified with. A new
-- client id is a new app for the operator group: submit the profile again.
-- An approved generation that was unverified gets its first client id only
-- when the operator group approved it.
CREATE FUNCTION agent_profile_client_fixed() RETURNS trigger AS $$
BEGIN
    IF OLD.approved_at IS NOT NULL AND OLD.identity_verified_at IS NOT NULL
       AND (NEW.entra_client_id IS DISTINCT FROM OLD.entra_client_id OR NEW.identity_verified_at IS NULL) THEN
        RAISE EXCEPTION 'agent profile %/% generation % was approved for another client id', OLD.namespace, OLD.name, OLD.generation
            USING ERRCODE = 'check_violation', CONSTRAINT = 'agent_profile_client_fixed';
    END IF;
    IF OLD.approved_at IS NOT NULL AND OLD.identity_verified_at IS NULL AND NEW.identity_verified_at IS NOT NULL
       AND NOT EXISTS (SELECT 1 FROM agent_profile_app_approvals a
           WHERE a.namespace = OLD.namespace AND a.name = OLD.name AND a.generation = OLD.generation AND a.content_hash = OLD.spec_hash
             AND a.approved_by_oid <> OLD.submitted_by_oid AND a.approved_by <> OLD.submitted_by
             AND NOT EXISTS (SELECT 1 FROM agent_profile_team_approvals t
                 WHERE t.namespace = a.namespace AND t.name = a.name AND t.generation = a.generation
                   AND (t.approved_by_oid IS NOT DISTINCT FROM a.approved_by_oid OR t.approved_by IS NOT DISTINCT FROM a.approved_by))) THEN
        RAISE EXCEPTION 'agent profile %/% generation % has no operator approval for its first client id', OLD.namespace, OLD.name, OLD.generation
            USING ERRCODE = 'check_violation', CONSTRAINT = 'agent_profile_client_fixed';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER agent_profile_client_fixed BEFORE UPDATE OF entra_client_id, identity_verified_at ON agent_profile_generations
    FOR EACH ROW EXECUTE FUNCTION agent_profile_client_fixed();

-- S2: one person fills one approval role per generation. The operator
-- approval of a new app comes from neither the submitter nor a team approver,
-- by oid or NAVident.
CREATE OR REPLACE FUNCTION agent_profile_publish_needs_app() RETURNS trigger AS $$
DECLARE
    s JSONB;
    h TEXT;
    sub_oid UUID;
    sub_name TEXT;
BEGIN
    IF NEW.published_generation IS NOT NULL
       AND (TG_OP = 'INSERT' OR NEW.published_generation IS DISTINCT FROM OLD.published_generation) THEN
        SELECT spec, spec_hash, submitted_by_oid, submitted_by INTO s, h, sub_oid, sub_name FROM agent_profile_generations
            WHERE namespace = NEW.namespace AND name = NEW.name AND generation = NEW.published_generation;
        IF NOT agent_profile_app_known(NEW.namespace, s->'identity'->>'cluster', s->'identity'->>'app', NEW.name, NEW.published_generation)
           AND NOT EXISTS (SELECT 1 FROM agent_profile_app_approvals a
               WHERE a.namespace = NEW.namespace AND a.name = NEW.name AND a.generation = NEW.published_generation
                 AND a.content_hash = h AND a.approved_by_oid <> sub_oid AND a.approved_by <> sub_name
                 AND NOT EXISTS (SELECT 1 FROM agent_profile_team_approvals t
                     WHERE t.namespace = a.namespace AND t.name = a.name AND t.generation = a.generation
                       AND (t.approved_by_oid IS NOT DISTINCT FROM a.approved_by_oid OR t.approved_by IS NOT DISTINCT FROM a.approved_by))) THEN
            RAISE EXCEPTION 'agent profile %/% generation % is a new app without operator approval', NEW.namespace, NEW.name, NEW.published_generation
                USING ERRCODE = 'check_violation';
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- S7: where an MCPServer generation came from. Self-approval is only for a
-- person in /fleet, never for CI. Rows before this came from /fleet; new rows
-- default to ci, so an insert that does not say fails closed.
ALTER TABLE server_versions ADD COLUMN origin TEXT NOT NULL DEFAULT 'person' CHECK (origin IN ('person', 'ci'));
ALTER TABLE server_versions ALTER COLUMN origin SET DEFAULT 'ci';
-- A CI generation approved by a person needs an approver who is provably not
-- the submitter: both oids present and different, and another NAVident.
ALTER TABLE server_versions ADD CONSTRAINT server_versions_self_approval_person CHECK (origin = 'person' OR approved_by IS NULL OR COALESCE(approved_via IN ('auto', 'seed'), false)
    OR (self_approved IS NOT TRUE AND approved_by_oid IS NOT NULL AND submitted_by_oid IS NOT NULL
        AND approved_by_oid <> submitted_by_oid AND approved_by <> submitted_by));
