-- The nødstopp detector reads recent audit rows every sweep (#2686).
-- Runs outside a transaction. A failed earlier attempt can leave an INVALID
-- index, so it is dropped and built again until the migration is recorded.
DROP INDEX CONCURRENTLY IF EXISTS audit_events_at;
CREATE INDEX CONCURRENTLY audit_events_at ON audit_events (at);
