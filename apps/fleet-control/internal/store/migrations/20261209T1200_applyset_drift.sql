-- #3599 part 3: the expected state gains the spec hash of the generation the
-- apply left live (pending, else published). Labels and annotations are not
-- part of it: CI never writes them, /fleet owns them. NULL is a row from
-- before this migration; the next apply fills it.
ALTER TABLE binding_objects ADD COLUMN content_hash TEXT;

-- Decision 4: an object this binding created and last wrote, absent from a
-- later apply, gets a deletion proposal. It names the object by uid and the
-- generation seen, so a recreate or a newer generation never matches it. An
-- apply that has the object again invalidates it. Confirmation in /fleet
-- comes later and rechecks under the binding and server locks.
CREATE TABLE deletion_proposals (
    id                  BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    object_uid          UUID        NOT NULL,
    observed_generation INT         NOT NULL,
    binding_uid         UUID        NOT NULL,
    kind                TEXT        NOT NULL,
    namespace           TEXT        NOT NULL,
    name                TEXT        NOT NULL,
    sha                 TEXT        NOT NULL CHECK (sha ~ '^[0-9a-f]{40}$'),
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    invalidated_at      TIMESTAMPTZ
);
CREATE UNIQUE INDEX deletion_proposals_one_open ON deletion_proposals (object_uid) WHERE invalidated_at IS NULL;
