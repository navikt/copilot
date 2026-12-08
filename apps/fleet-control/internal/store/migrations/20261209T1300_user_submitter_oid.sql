-- #3599 review: a new User generation must carry the submitter's oid. Legacy
-- rows without one stay as they are and stay revocable: an update is refused
-- only when it makes a row a User row without an oid that was not one before.
-- A CHECK, even NOT VALID, would also refuse every update of those rows.
CREATE FUNCTION server_versions_user_oid() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.submitted_by_kind = 'User' AND NEW.submitted_by_oid IS NULL AND (TG_OP = 'INSERT'
        OR OLD.submitted_by_kind IS DISTINCT FROM 'User' OR OLD.submitted_by_oid IS NOT NULL) THEN
        RAISE EXCEPTION 'a User generation needs submitted_by_oid' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER server_versions_user_oid BEFORE INSERT OR UPDATE ON server_versions
    FOR EACH ROW EXECUTE FUNCTION server_versions_user_oid();
