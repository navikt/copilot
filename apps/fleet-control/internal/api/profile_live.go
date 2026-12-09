package api

import "time"

// ProfileRef names an agent profile.
type ProfileRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// orderableProfileSQL selects a published, live profile generation.
const orderableProfileSQL = `SELECT r.namespace, r.name, g.generation, g.spec::text
	FROM agent_profile_resources r
	JOIN agent_profile_generations g ON g.namespace = r.namespace AND g.name = r.name AND g.generation = r.published_generation
	WHERE NOT r.revoked AND g.revoked_at IS NULL AND NOT g.blocked AND g.approved_at IS NOT NULL
	  AND g.expires_at > now() AND `

// profileGrantsLiveSQL requires every grant on generation g (at least one) to
// have an unrevoked agent_profile_grants row matching g.grant_hashes, a
// published MCP server with a live published version, and no server version
// revoked at or after the grant. Rows with empty, missing or malformed
// grant_hashes or spec.grants fail closed.
const profileGrantsLiveSQL = `(
	jsonb_typeof(g.grant_hashes) = 'object'
	AND EXISTS (SELECT 1 FROM jsonb_object_keys(CASE WHEN jsonb_typeof(g.grant_hashes) = 'object' THEN g.grant_hashes ELSE '{}'::jsonb END))
	AND jsonb_typeof(g.spec->'grants') = 'array'
	AND jsonb_array_length(CASE WHEN jsonb_typeof(g.spec->'grants') = 'array' THEN g.spec->'grants' ELSE '[]'::jsonb END) > 0
	AND NOT EXISTS (
		SELECT 1
		FROM jsonb_array_elements(CASE WHEN jsonb_typeof(g.spec->'grants') = 'array' THEN g.spec->'grants' ELSE '[]'::jsonb END) gr
		WHERE COALESCE(gr->'serverRef'->>'namespace', '') = ''
		   OR COALESCE(gr->'serverRef'->>'name', '') = ''
		   OR NOT ((CASE WHEN jsonb_typeof(g.grant_hashes) = 'object' THEN g.grant_hashes ELSE '{}'::jsonb END) ? ((gr->'serverRef'->>'namespace') || '/' || (gr->'serverRef'->>'name')))
	)
	AND NOT EXISTS (
		SELECT 1
		FROM jsonb_object_keys(CASE WHEN jsonb_typeof(g.grant_hashes) = 'object' THEN g.grant_hashes ELSE '{}'::jsonb END) k
		WHERE NOT EXISTS (
			SELECT 1
			FROM agent_profile_grants a
			JOIN servers s
			  ON s.namespace = split_part(k, '/', 1)
			 AND s.name = split_part(k, '/', 2)
			 AND k = s.namespace || '/' || s.name
			JOIN server_versions pv
			  ON pv.namespace = s.namespace
			 AND pv.name = s.name
			 AND pv.version = s.published_version
			WHERE a.namespace = g.namespace
			  AND a.name = g.name
			  AND a.generation = g.generation
			  AND a.server = k
			  AND a.revoked_at IS NULL
			  AND NULLIF(g.grant_hashes->>k, '') IS NOT NULL
			  AND a.content_hash = g.grant_hashes->>k
			  AND s.status = 'published'
			  AND jsonb_typeof(pv.spec->'upstream') = 'object'
			  AND pv.revoked_at IS NULL
			  AND NOT pv.blocked
			  AND NOT EXISTS (
				SELECT 1
				FROM server_versions v
				WHERE v.namespace = s.namespace
				  AND v.name = s.name
				  AND v.revoked_at >= a.granted_at
			  )
		)
	)
)`

// defaultMaxRuntime is FLEET_RUNTIME_MAX_JOB_RUNTIME when unset.
const defaultMaxRuntime = time.Hour
