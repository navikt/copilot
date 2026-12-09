-- RepositoryBinding (#3596): a team binds a GitHub repository, by id, to its
-- namespace. A second person in the team approves it at one generation.
-- declaration_verified_at stays NULL until the apply path checks the repo's
-- own declaration (#3597); apply refuses a binding without it.
CREATE TABLE repository_bindings (
    namespace               TEXT        NOT NULL,
    name                    TEXT        NOT NULL,
    uid                     UUID        NOT NULL DEFAULT gen_random_uuid(),
    generation              BIGINT      NOT NULL DEFAULT 1,
    resource_version        BIGINT      NOT NULL DEFAULT 1,
    repository_id           BIGINT      NOT NULL CHECK (repository_id > 0),
    repository_owner_id     BIGINT      NOT NULL CHECK (repository_owner_id > 0),
    proposed_by             TEXT        NOT NULL,
    proposed_by_oid         UUID        NOT NULL,
    approved_by             TEXT,
    approved_by_oid         UUID,
    approved_generation     BIGINT,
    approved_at             TIMESTAMPTZ,
    declaration_verified_at TIMESTAMPTZ,
    revoked_at              TIMESTAMPTZ,
    revoked_by              TEXT,
    revoked_reason          TEXT,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (namespace, name),
    CONSTRAINT repository_bindings_four_eyes CHECK (approved_by_oid IS NULL OR approved_by_oid <> proposed_by_oid)
);

-- One live binding per repository and team. Teams may each hold an
-- unverified binding for the same repository, so a proposal cannot squat it
-- or reveal another team's binding.
CREATE UNIQUE INDEX repository_bindings_one_active_per_ns ON repository_bindings (namespace, repository_id) WHERE revoked_at IS NULL;
-- One verified binding per repository across all namespaces: #3597 sets
-- declaration_verified_at in the transaction that verifies, and the loser
-- gets 409 RepositoryAlreadyBound then.
CREATE UNIQUE INDEX repository_bindings_one_verified ON repository_bindings (repository_id) WHERE declaration_verified_at IS NOT NULL AND revoked_at IS NULL;
