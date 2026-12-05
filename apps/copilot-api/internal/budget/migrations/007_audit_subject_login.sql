ALTER TABLE budget_audit ADD COLUMN subject_login text;

UPDATE budget_audit AS a
SET subject_login = r.github_login
FROM budget_raises AS r
WHERE a.action = 'free_text_read' AND a.raise_id = r.id AND a.subject_login IS NULL;

-- Old replicas can still insert free-text read audits without the snapshot during rollout.
-- The lookup names the audit table's own schema, so neither search_path nor a temporary table can supply the login.
CREATE FUNCTION budget_audit_snapshot_subject() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog AS $$
BEGIN
    EXECUTE format('SELECT github_login FROM %I.budget_raises WHERE id = $1', TG_TABLE_SCHEMA)
        INTO NEW.subject_login USING NEW.raise_id;
    RETURN NEW;
END;
$$;

CREATE TRIGGER budget_audit_snapshot_subject
    BEFORE INSERT ON budget_audit
    FOR EACH ROW
    WHEN (NEW.action = 'free_text_read' AND NEW.subject_login IS NULL AND NEW.raise_id IS NOT NULL)
    EXECUTE FUNCTION budget_audit_snapshot_subject();
