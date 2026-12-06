-- Set once, in the transaction that writes the grant_lapsed audit row, so
-- audit retention can never make a lapse be reported twice (#3152).
ALTER TABLE agent_profile_grants ADD COLUMN lapsed_at TIMESTAMPTZ;
