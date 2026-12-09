-- Legacy PR 3: spec is the only source of a route. Drops the pre-005 route
-- columns and the 001 CHECKs on them. A version without spec has its route
-- only in those columns, so the migration stops instead of losing it.
-- No rollback to an image from before this migration.
DO $$
DECLARE n bigint;
BEGIN
    SELECT count(*) INTO n FROM server_versions WHERE spec IS NULL;
    IF n > 0 THEN
        RAISE EXCEPTION 'server_versions: % row(s) have no spec; their route exists only in the legacy columns. Fill spec or delete them before this migration', n;
    END IF;
END $$;

ALTER TABLE server_versions ALTER COLUMN spec SET NOT NULL;
-- DROP COLUMN also drops every CHECK that names the column.
ALTER TABLE server_versions
    DROP COLUMN route_path,
    DROP COLUMN target,
    DROP COLUMN upstream_url,
    DROP COLUMN enabled,
    DROP COLUMN tools;
