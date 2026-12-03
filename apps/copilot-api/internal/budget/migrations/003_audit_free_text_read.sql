-- PRD #3254 K4: an admin reading a raise's free text writes one audit row.
-- The row holds raise_id and the admin's GitHub login as actor, never the text.
-- Rows are kept for at least one year (owner decision 3, 2 December 2026).

ALTER TABLE budget_audit DROP CONSTRAINT budget_audit_action_check;
ALTER TABLE budget_audit ADD CONSTRAINT budget_audit_action_check
    CHECK (action IN ('raise', 'retry', 'admin_override', 'expire_delete', 'retention', 'free_text_read'));

COMMENT ON TABLE budget_audit IS 'One row per GitHub call (or dry-run), and one per admin read of a raise''s free text. Never the free text itself.';
