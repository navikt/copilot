-- Legacy PR 3: spec is the only source of a route. Drops the pre-005 route
-- columns and the 001 CHECKs on them. A version without spec has its route
-- only in those columns, so the migration stops instead of losing it.
-- No rollback to an image from before this migration.
DO $$
DECLARE n bigint;
BEGIN
    -- JSON null counts as missing, and a legacy route needs spec.upstream.app.
    -- Rerunnable: route_path is gone once this migration has run.
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = current_schema() AND table_name = 'server_versions' AND column_name = 'route_path') THEN
        EXECUTE $q$SELECT count(*) FROM server_versions
            WHERE spec IS NULL OR jsonb_typeof(spec) <> 'object'
               OR (route_path IS NOT NULL AND COALESCE(spec->'upstream'->>'app', '') = '')$q$ INTO n;
    ELSE
        SELECT count(*) INTO n FROM server_versions WHERE spec IS NULL OR jsonb_typeof(spec) <> 'object';
    END IF;
    IF n > 0 THEN
        RAISE EXCEPTION 'server_versions: % row(s) have no spec object, or a legacy route without spec.upstream.app; the route would be lost. Fill spec (and spec_hash) from the legacy columns before this migration; do not delete rows a server points to', n;
    END IF;
END $$;

ALTER TABLE server_versions ALTER COLUMN spec SET NOT NULL;
-- DROP COLUMN also drops every CHECK that names the column.
ALTER TABLE server_versions
    DROP COLUMN IF EXISTS route_path,
    DROP COLUMN IF EXISTS target,
    DROP COLUMN IF EXISTS upstream_url,
    DROP COLUMN IF EXISTS enabled,
    DROP COLUMN IF EXISTS tools;
