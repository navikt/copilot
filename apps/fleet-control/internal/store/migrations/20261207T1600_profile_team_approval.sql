-- #3583: another member of the profile's own team approves the whole
-- generation, by content hash. A profile publishes only when this row and
-- every grant exist. Additive; profiles published before this stay published.
CREATE TABLE agent_profile_team_approvals (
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

-- A replica still on the previous version publishes on the last grant alone.
-- The database refuses any move to a new published generation without the
-- team's approval, so a rolling deploy or rollback cannot skip it.
CREATE FUNCTION agent_profile_publish_needs_team() RETURNS trigger AS $$
BEGIN
    IF NEW.published_generation IS NOT NULL
       AND NEW.published_generation IS DISTINCT FROM OLD.published_generation
       AND NOT EXISTS (SELECT 1 FROM agent_profile_team_approvals a
           WHERE a.namespace = NEW.namespace AND a.name = NEW.name AND a.generation = NEW.published_generation) THEN
        RAISE EXCEPTION 'agent profile %/% generation % has no team approval', NEW.namespace, NEW.name, NEW.published_generation
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER agent_profile_publish_needs_team BEFORE UPDATE OF published_generation ON agent_profile_resources
    FOR EACH ROW EXECUTE FUNCTION agent_profile_publish_needs_team();
