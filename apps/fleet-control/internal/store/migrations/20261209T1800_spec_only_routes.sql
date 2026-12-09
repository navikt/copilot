-- Legacy PR 2: the route comes from spec alone. New versions leave
-- route_path, target, upstream_url and tools NULL, so the 001 CHECKs that tie
-- those columns together go. A new version still needs a registry entry or an
-- upstream object (NOT VALID: unpublished pre-005 drafts may lack both). The columns themselves are dropped in PR 3.

-- spec has no enabled flag: a generation disabled only through the legacy
-- column would come back callable, now or after a rollback. It serves nothing
-- today, so it is revoked and blocked here, with one audit row each.
WITH fixed AS (
    UPDATE server_versions SET revoked_at = clock_timestamp(), blocked = true
    WHERE NOT enabled AND revoked_at IS NULL AND NOT blocked
    RETURNING namespace, name, version
), stopped AS (
    -- A server whose published generation is one of them is revoked, as revokeServer does.
    UPDATE servers s SET status = 'revoked', pending_version = NULL, updated_at = now()
    FROM fixed f WHERE s.namespace = f.namespace AND s.name = f.name AND s.published_version = f.version AND s.status = 'published'
)
INSERT INTO audit_events (actor, actor_kind, action, resource_kind, namespace, name, version, generation, detail)
SELECT 'fleet-control', 'System', 'revoked', 'MCPServer', namespace, name, version, version,
       jsonb_build_object('reason', 'LegacyDisabledRevoked', 'blocked', true, 'by', 'platform')
FROM fixed;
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
