-- F180 PR 2. A notice goes to the team it is about: a revoked grant on another
-- team's MCP server is told to the profile's team and the server's team.
-- NULL team means the resource's own namespace (rows from 20261209T1400).
ALTER TABLE notice_outbox ADD COLUMN team TEXT;
-- The MCP server whose grant was revoked: a resource name, never a person.
ALTER TABLE notice_outbox ADD COLUMN server TEXT;
ALTER TABLE notice_outbox DROP CONSTRAINT notice_outbox_change_check;
ALTER TABLE notice_outbox ADD CONSTRAINT notice_outbox_change_check
    CHECK (change IN ('created', 'published', 'widened', 'revoked', 'access-revoked'));

-- The publish guards fire on UPDATE OF published_generation. A row inserted
-- already published would skip them (G3, G6), so that is refused: every
-- publish is an UPDATE after the generation exists.
CREATE FUNCTION publish_not_on_insert() RETURNS trigger AS $$
BEGIN
    IF NEW.published_generation IS NOT NULL THEN
        RAISE EXCEPTION '%/%: a % is inserted unpublished and published by an update', NEW.namespace, NEW.name, TG_TABLE_NAME
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER workload_binding_publish_not_on_insert BEFORE INSERT ON workload_binding_resources
    FOR EACH ROW EXECUTE FUNCTION publish_not_on_insert();
CREATE TRIGGER agent_profile_publish_not_on_insert BEFORE INSERT ON agent_profile_resources
    FOR EACH ROW EXECUTE FUNCTION publish_not_on_insert();
