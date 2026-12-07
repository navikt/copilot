-- The nødstopp detector reads recent audit rows every sweep (#2686). Additive; older binaries ignore it.
CREATE INDEX audit_events_at ON audit_events (at);
