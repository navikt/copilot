-- Legacy PR 2: the route comes from spec alone. New versions leave
-- route_path, target, upstream_url and tools NULL, so the 001 CHECKs that tie
-- those columns together go. A new version still needs a registry entry or an
-- upstream object (NOT VALID: unpublished pre-005 drafts may lack both). The columns themselves are dropped in PR 3.

-- spec has no enabled flag: a published version disabled only through the
-- legacy column would come back callable, now or after a rollback. Stop here instead.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM server_versions v WHERE NOT v.enabled AND v.revoked_at IS NULL AND NOT v.blocked) THEN
        RAISE EXCEPTION 'a server_versions row that is not revoked has enabled = false; revoke that generation before this migration';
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
    CHECK (COALESCE(jsonb_typeof(registry) = 'object', false) OR COALESCE(jsonb_typeof(spec->'upstream') = 'object', false)) NOT VALID;
