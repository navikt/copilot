-- Legacy PR 2: the route comes from spec alone. New versions leave
-- route_path, target, upstream_url and tools NULL, so the 001 CHECKs that tie
-- those columns together go. A new version still needs a registry entry or an
-- upstream object (NOT VALID: unpublished pre-005 drafts may lack both). The columns themselves are dropped in PR 3.

-- spec has no enabled flag: a published version disabled only through the
-- legacy column would come back callable. Stop here instead.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM servers s JOIN server_versions v ON v.namespace = s.namespace AND v.name = s.name AND v.version = s.published_version WHERE NOT v.enabled) THEN
        RAISE EXCEPTION 'a published server_versions row has enabled = false; revoke the server before this migration';
    END IF;
END $$;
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
    CHECK (registry IS NOT NULL OR COALESCE(jsonb_typeof(spec->'upstream') = 'object', false)) NOT VALID;
