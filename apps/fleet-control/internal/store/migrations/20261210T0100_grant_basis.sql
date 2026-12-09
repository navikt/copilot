-- F183: why a grant exists. Consent is the owner team's explicit grant (G5)
-- or the team's own submission (G5b); Level is written by fleet-control when
-- the server's consumer access level covers every tool the profile asks for.
-- Existing rows are Consent. No client sets this column.
ALTER TABLE agent_profile_grants ADD COLUMN basis TEXT NOT NULL DEFAULT 'Consent' CHECK (basis IN ('Level', 'Consent'));
