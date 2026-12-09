-- Legacy PR 2: the route comes from spec alone. New versions leave
-- route_path, target, upstream_url and tools NULL, so the 001 CHECKs that tie
-- those columns together go. A version still needs a registry entry or an
-- upstream. The columns themselves are dropped in PR 3.
DO $$
DECLARE c text;
BEGIN
    FOR c IN SELECT conname FROM pg_constraint
        WHERE conrelid = 'server_versions'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) LIKE '%route_path%'
    LOOP
        EXECUTE format('ALTER TABLE server_versions DROP CONSTRAINT %I', c);
    END LOOP;
END $$;

ALTER TABLE server_versions ADD CONSTRAINT server_versions_registry_or_upstream
    CHECK (registry IS NOT NULL OR spec ? 'upstream');
