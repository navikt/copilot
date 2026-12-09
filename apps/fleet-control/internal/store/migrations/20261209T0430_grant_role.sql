-- #3760 (W2): one person fills one approval role per generation, grants
-- included. The operator approval of a first Autonomous generation comes from
-- neither the submitter, a team approver nor anyone who granted access in it,
-- by oid or NAVident. Same function as 20261209T0200 plus the grant check.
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
                  AND t.generation = g.generation AND (t.approved_by_oid = o.approved_by_oid OR t.approved_by = o.approved_by))
              AND NOT EXISTS (SELECT 1 FROM agent_profile_grants a WHERE a.namespace = g.namespace AND a.name = g.name
                  AND a.generation = g.generation AND (a.granted_by_oid = o.approved_by_oid OR a.granted_by = o.approved_by))) THEN
        RAISE EXCEPTION 'agent profile %/% generation % is Autonomous for the first time and has no operator approval', g.namespace, g.name, g.generation
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- The same rule on grant writes: no grant from whoever already gave the
-- generation's operator approval, whatever writes the row.
CREATE FUNCTION agent_profile_grant_not_operator() RETURNS trigger AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM agent_profile_operator_approvals o
            WHERE o.namespace = NEW.namespace AND o.name = NEW.name AND o.generation = NEW.generation
              AND (o.approved_by_oid = NEW.granted_by_oid OR o.approved_by = NEW.granted_by)) THEN
        RAISE EXCEPTION 'agent profile %/% generation %: the operator approver cannot also grant access', NEW.namespace, NEW.name, NEW.generation
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER agent_profile_grant_not_operator BEFORE INSERT OR UPDATE OF granted_by, granted_by_oid ON agent_profile_grants
    FOR EACH ROW EXECUTE FUNCTION agent_profile_grant_not_operator();
