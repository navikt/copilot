-- The team no longer writes the agent's client id; fleet-control looks it up
-- in AZURE_APP_PRE_AUTHORIZED_APPS (00 del 9 S6). A generation submitted
-- before the app is pre-authorized has no id yet. Widens the check: a row
-- without an identity is allowed only while it is unverified.
ALTER TABLE agent_profile_generations
    DROP CONSTRAINT agent_profile_generations_identity_present,
    ADD CONSTRAINT agent_profile_generations_identity_present
        CHECK (entra_client_id IS NOT NULL OR identity_subject IS NOT NULL OR identity_verified_at IS NULL);
