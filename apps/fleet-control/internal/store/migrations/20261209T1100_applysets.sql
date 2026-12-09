-- #3599: applysets. The operation row is keyed by binding and commit: an
-- identical retry replays it, a different body under the same key is 409.
-- sources holds each object's source {path, blob} as sent; it is not
-- trusted until #3772 checks it against GitHub.
CREATE TABLE applyset_operations (
    binding_uid UUID        NOT NULL,
    sha         TEXT        NOT NULL CHECK (sha ~ '^[0-9a-f]{40}$'),
    body_hash   TEXT        NOT NULL,
    code        INT         NOT NULL,
    response    JSONB       NOT NULL,
    sources     JSONB       NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (binding_uid, sha)
);

-- The newest token iat an apply committed with; a token not newer is StaleRun.
CREATE TABLE binding_apply_state (
    binding_uid UUID        PRIMARY KEY,
    last_sha    TEXT        NOT NULL,
    last_iat    TIMESTAMPTZ NOT NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Requests per binding per hour, shared by every replica. Written outside the
-- apply transaction, so a refused apply still counts.
CREATE TABLE ci_rate (
    binding_uid  UUID        NOT NULL,
    window_start TIMESTAMPTZ NOT NULL,
    count        INT         NOT NULL,
    PRIMARY KEY (binding_uid, window_start)
);

-- What the last apply through a binding left on each object: the expected
-- state of the next apply. #3599 part 3 adds content and metadata hashes.
CREATE TABLE binding_objects (
    binding_uid          UUID        NOT NULL,
    kind                 TEXT        NOT NULL,
    namespace            TEXT        NOT NULL,
    name                 TEXT        NOT NULL,
    object_uid           UUID        NOT NULL,
    published_generation INT,
    pending_generation   INT,
    created_by_binding   BOOLEAN     NOT NULL,
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (binding_uid, kind, namespace, name)
);
