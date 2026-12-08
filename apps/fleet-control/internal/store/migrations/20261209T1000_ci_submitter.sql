-- #3599: a generation submitted by fleet-deploy (applysets) has kind CI: no
-- person oid, the binding it came through, and GitHub's numeric actor_id.
-- The username is never stored. Any eligible team member may approve it
-- (decision Q1); self-approval by the committer is not detectable.
ALTER TABLE server_versions
    ADD COLUMN ci_actor_id BIGINT,
    ADD COLUMN binding_uid UUID;
ALTER TABLE server_versions DROP CONSTRAINT server_versions_submitted_by_kind_check;
ALTER TABLE server_versions ADD CONSTRAINT server_versions_submitted_by_kind_check
    CHECK (submitted_by_kind IN ('User', 'Application', 'System', 'CI'));
-- CI: origin ci, oid NULL, binding set. Nothing else carries a binding.
-- NOT VALID: old User rows without an oid stay; every new row is checked.
ALTER TABLE server_versions ADD CONSTRAINT server_versions_ci_submitter
    CHECK (CASE submitted_by_kind
        WHEN 'CI' THEN submitted_by_oid IS NULL AND binding_uid IS NOT NULL AND ci_actor_id IS NOT NULL AND origin = 'ci'
        WHEN 'User' THEN submitted_by_oid IS NOT NULL AND binding_uid IS NULL
        ELSE binding_uid IS NULL END) NOT VALID;
-- S7 with CI: a person-approved CI generation needs an approver oid; a CI
-- submitter has no oid, so only the User branch compares the two.
ALTER TABLE server_versions DROP CONSTRAINT server_versions_self_approval_person;
ALTER TABLE server_versions ADD CONSTRAINT server_versions_self_approval_person CHECK (origin = 'person' OR approved_by IS NULL OR COALESCE(approved_via IN ('auto', 'seed'), false)
    OR (self_approved IS NOT TRUE AND approved_by_oid IS NOT NULL
        AND ((submitted_by_kind = 'CI' AND submitted_by_oid IS NULL AND binding_uid IS NOT NULL)
            OR (submitted_by_oid IS NOT NULL AND approved_by_oid <> submitted_by_oid AND approved_by <> submitted_by))));
