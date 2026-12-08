-- #3674: the first profile for an app (cluster, namespace, app) also needs an
-- approval from the operator group, not the submitter. An app is known once
-- any generation for it has been published; profiles published before this
-- count as known. Additive.
CREATE TABLE agent_profile_app_approvals (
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

-- agent_profile_app_known is true when (ns, cluster, app) has a published
-- generation other than (name, gen). It takes the app's advisory lock first,
-- so two first profiles for one app are decided one after the other.
CREATE FUNCTION agent_profile_app_known(ns TEXT, cluster TEXT, app TEXT, pname TEXT, gen INT) RETURNS boolean AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('fleet-app:' || ns || ':' || cluster || ':' || app, 0));
    RETURN EXISTS (SELECT 1 FROM agent_profile_generations g
        WHERE g.namespace = ns AND g.spec->'identity'->>'cluster' = cluster AND g.spec->'identity'->>'app' = app
          AND g.approved_at IS NOT NULL AND NOT (g.name = pname AND g.generation = gen));
END;
$$ LANGUAGE plpgsql;

-- Backstop for every publish path, a replica on the previous version included.
CREATE FUNCTION agent_profile_publish_needs_app() RETURNS trigger AS $$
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
                 AND a.content_hash = h AND a.approved_by_oid IS DISTINCT FROM sub_oid AND a.approved_by <> sub_name) THEN
            RAISE EXCEPTION 'agent profile %/% generation % is a new app without operator approval', NEW.namespace, NEW.name, NEW.published_generation
                USING ERRCODE = 'check_violation';
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER agent_profile_publish_needs_app BEFORE INSERT OR UPDATE OF published_generation ON agent_profile_resources
    FOR EACH ROW EXECUTE FUNCTION agent_profile_publish_needs_app();
