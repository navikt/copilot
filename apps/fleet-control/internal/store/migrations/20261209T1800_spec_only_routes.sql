-- Legacy PR 2: the route comes from spec alone. New versions leave
-- route_path, target, upstream_url and tools NULL, so the 001 CHECKs that tie
-- those columns together go. A new version still needs a registry entry or an
-- upstream object (NOT VALID: unpublished pre-005 drafts may lack both). The columns themselves are dropped in PR 3.

-- spec has no enabled flag: a generation disabled only through the legacy
-- column would come back callable, now or after a rollback. It serves nothing
-- today, so it is revoked and blocked here. A published server on such a
-- generation is revoked, as revokeServer does, whatever the generation's own
-- state. An older generation gets revoked_at = created_at, as in 005, so the
-- live-grant check (revoked_at >= granted_at) does not touch grants on the
-- newer published generation, and its audit action moves no status time.
-- Re-running changes nothing and writes no audit row.
WITH cur AS (
    UPDATE server_versions v SET revoked_at = COALESCE(v.revoked_at, clock_timestamp()), blocked = true
    FROM servers s
    WHERE s.namespace = v.namespace AND s.name = v.name AND s.published_version = v.version
      AND s.status = 'published' AND NOT v.enabled
    RETURNING v.namespace, v.name, v.version
), old AS (
    UPDATE server_versions v SET revoked_at = v.created_at, blocked = true
    WHERE NOT v.enabled AND v.revoked_at IS NULL AND NOT v.blocked
      AND NOT EXISTS (SELECT 1 FROM servers s WHERE s.namespace = v.namespace AND s.name = v.name
                      AND s.published_version = v.version AND s.status = 'published')
    RETURNING v.namespace, v.name, v.version
), stopped AS (
    UPDATE servers s SET status = 'revoked', pending_version = NULL, updated_at = now()
    FROM cur c WHERE s.namespace = c.namespace AND s.name = c.name
)
INSERT INTO audit_events (actor, actor_kind, action, resource_kind, namespace, name, version, generation, detail)
SELECT 'fleet-control', 'System', 'revoked', 'MCPServer', namespace, name, version, version,
       jsonb_build_object('reason', 'LegacyDisabledRevoked', 'blocked', true, 'by', 'platform')
FROM cur
UNION ALL
SELECT 'fleet-control', 'System', 'legacy_disabled_revoked', 'MCPServer', namespace, name, version, version,
       jsonb_build_object('reason', 'LegacyDisabledRevoked', 'blocked', true, 'by', 'platform')
FROM old;
DO $$
DECLARE c text;
BEGIN
    FOR c IN SELECT conname FROM pg_constraint
        WHERE conrelid = 'server_versions'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) LIKE '%route_path%'
    LOOP
        EXECUTE format('ALTER TABLE server_versions DROP CONSTRAINT %I', c);
    END LOOP;
END $$;

ALTER TABLE server_versions DROP CONSTRAINT IF EXISTS server_versions_registry_or_upstream;
ALTER TABLE server_versions ADD CONSTRAINT server_versions_registry_or_upstream
    CHECK (COALESCE(jsonb_typeof(registry) = 'object', false) OR COALESCE(jsonb_typeof(spec->'upstream') = 'object', false)) NOT VALID;
