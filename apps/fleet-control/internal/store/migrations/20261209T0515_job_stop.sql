-- Why a job stopped and who stopped it (#3757): cause, message (at most 500
-- characters), actor kind, by (ident or app, never shown), client, and kill
-- (a kill outranks a cancel). NULL on rows from before this migration.
ALTER TABLE runtime_jobs ADD COLUMN stop JSONB;

-- Break-glass stamps the jobs it cancels like SetKillSwitch does; otherwise unchanged.
CREATE OR REPLACE FUNCTION public.fleet_break_glass_engage(p_scope TEXT, p_ident TEXT, p_reason TEXT) RETURNS INT
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $$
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
    PERFORM pg_catalog.pg_advisory_xact_lock(pg_catalog.hashtextextended('fleet-control/kill-switch', 0));
    INSERT INTO public.runtime_kill_switches (scope, reason, set_by, set_by_operator) VALUES (p_scope, v_reason, p_ident, true)
        ON CONFLICT (scope) DO UPDATE SET reason = v_reason, set_by = p_ident, set_at = now(), set_by_operator = true;
    INSERT INTO public.audit_events (actor, actor_kind, action, namespace, name, detail)
        VALUES (p_ident, 'User', 'kill_switch', v_team, p_scope,
                jsonb_build_object('scope', p_scope, 'on', true, 'reason', v_reason, 'via', 'break-glass', 'db_user', session_user::text));
    WITH c AS (
        UPDATE public.runtime_jobs SET state = 'cancelled', command = 'cancel', updated_at = now(),
            stop = COALESCE(stop, jsonb_build_object('cause', 'KillSwitch', 'kind', 'System', 'by', 'fleet-control', 'message', v_reason, 'kill', false))
        WHERE id IN (SELECT id FROM public.runtime_jobs WHERE state = 'queued' AND (p_scope = 'global' OR 'team:' || team = p_scope) ORDER BY id FOR UPDATE)
        RETURNING id, team
    ), a AS (
        INSERT INTO public.audit_events (actor, actor_kind, action, namespace, name, detail)
        SELECT p_ident, 'User', 'job_cancel', c.team, 'job/' || c.id,
               jsonb_build_object('before', 'queued', 'after', 'cancelled', 'kill_switch', p_scope, 'reason', v_reason, 'via', 'break-glass')
        FROM c
        RETURNING 1
    )
    SELECT count(*) INTO v_cancelled FROM a;
    RETURN v_cancelled;
END $$;
