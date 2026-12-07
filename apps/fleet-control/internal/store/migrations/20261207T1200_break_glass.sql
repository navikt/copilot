-- Break-glass kill switch (00-helhet part 9 B1): with my-copilot down, an
-- operator connects to the database and, as a member of fleet_break_glass,
-- calls this one function. It only turns a switch on; nothing can turn one
-- off here. It writes the switch, the audit row and the cancelled queued
-- jobs in one transaction, like SetKillSwitch. The switch is marked as set by
-- the operator team, so only the operator group can release it in /fleet.
-- SECURITY DEFINER runs it as the owner; the role itself has no table rights.
CREATE FUNCTION fleet_break_glass_engage(p_scope TEXT, p_ident TEXT, p_reason TEXT) RETURNS INT
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public AS $$
DECLARE
    v_team TEXT;
    v_reason TEXT := btrim(p_reason);
    v_cancelled INT;
BEGIN
    IF p_scope IS NULL OR (p_scope <> 'global' AND p_scope !~ '^team:[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$') THEN
        RAISE EXCEPTION 'scope must be global or team:<name>';
    END IF;
    IF p_ident IS NULL OR p_ident !~ '^[A-Z][0-9]{6}$' THEN
        RAISE EXCEPTION 'ident must be your NAVident';
    END IF;
    IF v_reason IS NULL OR length(v_reason) NOT BETWEEN 1 AND 500 THEN
        RAISE EXCEPTION 'reason must be 1 to 500 characters';
    END IF;
    IF p_scope <> 'global' THEN
        v_team := substr(p_scope, 6);
    END IF;
    -- The same lock SetKillSwitch takes: job insert, claim and expiry see it.
    PERFORM pg_advisory_xact_lock(hashtextextended('fleet-control/kill-switch', 0));
    INSERT INTO runtime_kill_switches (scope, reason, set_by, set_by_operator) VALUES (p_scope, v_reason, p_ident, true)
        ON CONFLICT (scope) DO UPDATE SET reason = v_reason, set_by = p_ident, set_at = now(), set_by_operator = true;
    INSERT INTO audit_events (actor, actor_kind, action, namespace, name, detail)
        VALUES (p_ident, 'User', 'kill_switch', v_team, p_scope,
                jsonb_build_object('scope', p_scope, 'on', true, 'reason', v_reason, 'via', 'break-glass', 'db_user', session_user::text));
    WITH c AS (
        UPDATE runtime_jobs SET state = 'cancelled', command = 'cancel', updated_at = now()
        WHERE state = 'queued' AND (p_scope = 'global' OR 'team:' || team = p_scope)
        RETURNING id, team
    ), a AS (
        INSERT INTO audit_events (actor, actor_kind, action, namespace, name, detail)
        SELECT p_ident, 'User', 'job_cancel', c.team, 'job/' || c.id,
               jsonb_build_object('before', 'queued', 'after', 'cancelled', 'kill_switch', p_scope, 'reason', v_reason, 'via', 'break-glass')
        FROM c
        RETURNING 1
    )
    SELECT count(*) INTO v_cancelled FROM a;
    RETURN v_cancelled;
END $$;

REVOKE ALL ON FUNCTION fleet_break_glass_engage(TEXT, TEXT, TEXT) FROM PUBLIC;

-- Cluster-wide and NOLOGIN: membership is granted to a login role in the
-- drill runbook, never here. Another database on the cluster may have made it.
DO $$
BEGIN
    CREATE ROLE fleet_break_glass NOLOGIN;
EXCEPTION WHEN duplicate_object OR unique_violation THEN
    NULL;
END $$;
GRANT USAGE ON SCHEMA public TO fleet_break_glass;
GRANT EXECUTE ON FUNCTION fleet_break_glass_engage(TEXT, TEXT, TEXT) TO fleet_break_glass;
