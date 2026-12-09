-- The key is scoped per caller: the person (oid) and the app that sent it (azp), #3717 part 7.
-- Older rows get '' and are never replayed to a caller with an azp; they expire within 24 hours.
ALTER TABLE idempotency_keys ADD COLUMN azp TEXT NOT NULL DEFAULT '';
ALTER TABLE idempotency_keys DROP CONSTRAINT idempotency_keys_pkey;
ALTER TABLE idempotency_keys ADD PRIMARY KEY (environment, actor_oid, azp, method, path, key);
