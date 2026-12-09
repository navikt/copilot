-- Legacy PR 3: spec is the only source of a route. Drops the pre-005 route
-- columns and the 001 CHECKs on them. A version without spec has its route
-- only in those columns, so the migration stops instead of losing it.
-- No rollback to an image from before this migration.
DO $$
DECLARE n bigint;
BEGIN
    -- JSON null counts as missing. Each legacy column needs its spec counterpart:
    -- every one needs spec.upstream.app; upstream_url also spec.upstream.url, tools also spec.allowedTools.
    -- Rerunnable: the legacy columns are gone once this migration has run.
    -- pg_attribute on the regclass resolves the same table as the statements below.
    IF EXISTS (SELECT 1 FROM pg_attribute
               WHERE attrelid = 'server_versions'::regclass AND attname = 'route_path' AND NOT attisdropped) THEN
        -- 1800 dropped the CHECK that tied the legacy columns together, so check each one.
        EXECUTE $q$SELECT count(*) FROM server_versions
            WHERE spec IS NULL OR jsonb_typeof(spec) <> 'object'
               OR ((route_path IS NOT NULL OR target IS NOT NULL OR upstream_url IS NOT NULL OR tools IS NOT NULL)
                   AND COALESCE(spec->'upstream'->>'app', '') = '')
               OR (upstream_url IS NOT NULL AND COALESCE(spec->'upstream'->>'url', '') = '')
               OR (tools IS NOT NULL AND (jsonb_typeof(spec->'allowedTools') IS DISTINCT FROM 'array'
                                          OR jsonb_array_length(spec->'allowedTools') = 0))$q$ INTO n;
    ELSE
        SELECT count(*) INTO n FROM server_versions WHERE spec IS NULL OR jsonb_typeof(spec) <> 'object';
    END IF;
    IF n > 0 THEN
        RAISE EXCEPTION 'server_versions: % row(s) have no spec object, or a legacy route column without its spec value (upstream.app, upstream.url, allowedTools); the route would be lost. Fill spec (and spec_hash) from the legacy columns before this migration; do not delete rows a server points to', n;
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
