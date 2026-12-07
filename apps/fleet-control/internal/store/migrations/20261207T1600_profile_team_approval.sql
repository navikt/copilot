-- #3583: another member of the profile's own team approves the whole
-- generation, by content hash. A profile publishes only when this row and
-- every grant exist. Additive; profiles published before this stay published.
CREATE TABLE agent_profile_team_approvals (
    namespace TEXT NOT NULL,
    name TEXT NOT NULL,
    generation INT NOT NULL,
    content_hash TEXT NOT NULL,
    approved_by TEXT NOT NULL,
    approved_by_oid UUID NOT NULL,
    approved_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (namespace, name, generation),
    FOREIGN KEY (namespace, name, generation) REFERENCES agent_profile_generations
);
