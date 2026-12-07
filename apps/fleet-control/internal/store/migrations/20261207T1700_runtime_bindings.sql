-- RuntimeBinding (#3603): which teams' jobs a fleet-runtime client may claim.
-- The client ids stay in FLEET_RUNTIME_CLIENT_IDS (the manifest); the team
-- part moves here. A binding is proposed by one operator and approved by
-- another (by Entra oid). Rows seeded from the env list at start are approved
-- by the env itself, which already came through a reviewed PR.
CREATE TABLE runtime_bindings (
    name            TEXT PRIMARY KEY CHECK (name ~ '^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$'),
    client_id       TEXT NOT NULL UNIQUE,
    teams           TEXT[] NOT NULL CHECK (cardinality(teams) > 0),
    state           TEXT NOT NULL CHECK (state IN ('proposed', 'approved', 'revoked')),
    generation      BIGINT NOT NULL DEFAULT 1,
    proposed_by     TEXT NOT NULL,
    proposed_by_oid TEXT NOT NULL DEFAULT '',
    decided_by      TEXT,
    decided_by_oid  TEXT,
    decided_at      TIMESTAMPTZ,
    -- When the current generation was approved; NULL while proposed or when
    -- revoked before approval. The nødstopp detector reads approval intervals.
    approved_at     TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
