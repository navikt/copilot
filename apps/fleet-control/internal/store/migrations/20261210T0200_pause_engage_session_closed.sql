-- Break-glass writes the session_closed audit row the app writes on every close (#3890), in the same
-- transaction. Only the BudgetExceeded loop changes; the gate, lock, search_path and lock_timeout are as in
-- 20261209T2200_pause_engage.sql.
CREATE OR REPLACE FUNCTION public.fleet_pause_engage(p_scope TEXT, p_ident TEXT, p_reason TEXT) RETURNS INT
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET lock_timeout = '10s' AS $$
DECLARE
    v_team TEXT;
    v_reason TEXT;
    v_killed INT;
    v_sessions UUID[];
    v_s RECORD;
    v_priv RECORD;
BEGIN
    -- The gate comes first, before any lock: a caller who fails it must not hold up claim or heartbeat.
    IF session_user = current_user THEN
        RAISE EXCEPTION 'log in as yourself (nais postgres psql --access-level write), not as the owner';
    END IF;
    -- One privilege per check: has_table_privilege with a list is true when any one of them is held.
    FOR v_priv IN SELECT * FROM (VALUES
        ('public.runtime_kill_switches', 'SELECT'), ('public.runtime_kill_switches', 'INSERT'), ('public.runtime_kill_switches', 'UPDATE'),
        ('public.audit_events', 'INSERT'),
        ('public.agent_runs', 'SELECT'), ('public.agent_runs', 'UPDATE'),
        ('public.agent_sessions', 'SELECT'), ('public.agent_sessions', 'UPDATE'),
        ('public.run_leases', 'SELECT'), ('public.run_leases', 'UPDATE'), ('public.run_tokens', 'SELECT'), ('public.run_tokens', 'DELETE'),
        ('public.run_budget_reservations', 'SELECT'), ('public.run_budget_reservations', 'UPDATE'),
        ('public.run_budget_calls', 'SELECT'),
        ('public.agent_input_requests', 'SELECT'), ('public.agent_input_requests', 'UPDATE'), ('public.agent_session_events', 'INSERT')) AS p (tbl, priv)
    LOOP
        IF NOT has_table_privilege(session_user, v_priv.tbl::regclass, v_priv.priv) THEN
            RAISE EXCEPTION 'login % lacks % on %: break-glass needs Nais --access-level write', session_user, v_priv.priv, v_priv.tbl;
        END IF;
    END LOOP;
    IF NOT has_sequence_privilege(session_user, 'public.audit_events_id_seq'::regclass, 'USAGE') THEN
        RAISE EXCEPTION 'login % lacks USAGE on public.audit_events_id_seq: break-glass needs Nais --access-level write', session_user;
    END IF;
    IF current_setting('transaction_isolation') <> 'read committed' THEN
        RAISE EXCEPTION 'run in autocommit at read committed, not in a % transaction', current_setting('transaction_isolation');
    END IF;
    v_reason := btrim(p_reason);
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
    -- The same lock SetKillSwitch takes: claim, heartbeat, finish, sweep and the budget ledger see it.
    PERFORM pg_advisory_xact_lock(hashtextextended('fleet-control/kill-switch', 0));
    -- The actor is the login; the NAVident is only claimed, so it never becomes set_by or actor.
    INSERT INTO public.runtime_kill_switches (scope, reason, set_by, set_by_operator) VALUES (p_scope, v_reason, session_user, true)
        ON CONFLICT (scope) DO UPDATE SET reason = v_reason, set_by = session_user, set_at = now(), set_by_operator = true;
    INSERT INTO public.audit_events (actor, actor_kind, action, namespace, name, detail)
        VALUES (session_user, 'User', 'kill_switch', v_team, p_scope,
                jsonb_build_object('scope', p_scope, 'on', true, 'reason', v_reason, 'via', 'break-glass', 'db_user', session_user::text, 'claimed_ident', p_ident));
    WITH k AS (
        SELECT r.uid, s.uid AS session_uid, s.namespace, s.name, s.trace_id
        FROM public.agent_runs r JOIN public.agent_sessions s ON s.uid = r.session_uid
        WHERE r.state IN ('Queued', 'Running') AND (p_scope = 'global' OR 'team:' || s.namespace = p_scope)
        ORDER BY r.uid FOR UPDATE OF r
    ), runs AS (
        UPDATE public.agent_runs r SET state = 'Killed', reason = 'KillSwitch', message = v_reason, finished_at = now(),
            budget_used_micro_usd = (SELECT COALESCE(SUM(c.charged_micro_usd), 0) FROM public.run_budget_calls c WHERE c.run_uid = r.uid)
        WHERE r.uid IN (SELECT uid FROM k) RETURNING r.uid
    ), leases AS (
        UPDATE public.run_leases SET ended_at = now() WHERE ended_at IS NULL AND run_uid IN (SELECT uid FROM k) RETURNING 1
    ), tokens AS (
        DELETE FROM public.run_tokens WHERE run_uid IN (SELECT uid FROM k) RETURNING 1
    ), budget AS (
        UPDATE public.run_budget_reservations b
            SET settled_micro_usd = (SELECT COALESCE(SUM(c.charged_micro_usd), 0) FROM public.run_budget_calls c WHERE c.run_uid = b.run_uid), closed_at = now()
        WHERE b.closed_at IS NULL AND b.run_uid IN (SELECT uid FROM k) RETURNING b.session_uid
    ), a AS (
        INSERT INTO public.audit_events (actor, actor_kind, action, resource_kind, namespace, name, session_uid, run_uid, trace_id, detail)
        SELECT session_user, 'User', 'run_ended', 'AgentRun', k.namespace, k.name, k.session_uid, k.uid, k.trace_id,
               jsonb_build_object('state', 'Killed', 'reason', 'KillSwitch', 'kill_switch', p_scope, 'via', 'break-glass',
                                  'db_user', session_user::text, 'claimed_ident', p_ident)
        FROM k RETURNING 1
    )
    SELECT (SELECT count(*) FROM a), (SELECT array_agg(DISTINCT session_uid) FROM budget) INTO v_killed, v_sessions;
    -- Like settleRun in budget.go: an agentøkt whose settled spend reaches its cap closes BudgetExceeded. A
    -- separate statement, so it reads the reservations settled above. The cap mirrors purposeLimits; a purpose
    -- without one has cap 0. The parity test fails when the two drift.
    FOR v_s IN
        WITH l AS (
            SELECT s.uid FROM public.agent_sessions s
            WHERE s.uid = ANY (v_sessions) AND s.closed_at IS NULL
              AND (SELECT COALESCE(SUM(COALESCE(b.settled_micro_usd, b.reserved_micro_usd)), 0) FROM public.run_budget_reservations b WHERE b.session_uid = s.uid)
                  >= CASE s.purpose WHEN 'Production' THEN 25000000 ELSE 0 END
              AND NOT EXISTS (SELECT 1 FROM public.agent_runs r WHERE r.session_uid = s.uid AND r.state IN ('Queued', 'Running'))
            ORDER BY s.uid FOR UPDATE
        )
        UPDATE public.agent_sessions s SET closed_at = now(), closed_reason = 'BudgetExceeded' FROM l WHERE s.uid = l.uid
            RETURNING s.uid, s.namespace, s.name, s.trace_id
    LOOP
        UPDATE public.agent_input_requests SET state = 'Expired' WHERE session_uid = v_s.uid AND state = 'Pending';
        WITH n AS (UPDATE public.agent_sessions SET last_event_id = last_event_id + 1 WHERE uid = v_s.uid RETURNING last_event_id)
        INSERT INTO public.agent_session_events (session_uid, id, type, source, data)
            SELECT v_s.uid, n.last_event_id, 'session.closed', 'Fleet', jsonb_build_object('reason', 'BudgetExceeded') FROM n;
        -- The session_closed row closeSessionExtras writes, with the break-glass login as actor.
        INSERT INTO public.audit_events (actor, actor_kind, action, resource_kind, namespace, name, session_uid, trace_id, detail)
            VALUES (session_user, 'User', 'session_closed', 'AgentSession', v_s.namespace, v_s.name, v_s.uid, v_s.trace_id,
                    jsonb_build_object('reason', 'BudgetExceeded', 'via', 'break-glass', 'db_user', session_user::text, 'claimed_ident', p_ident));
    END LOOP;
    RETURN v_killed;
END $$;
-- CREATE OR REPLACE keeps the ACL, so this is a no-op on a rerun. Lookup of functions and operators
-- never uses pg_temp, so the unqualified built-ins above resolve in pg_catalog (tested).
GRANT EXECUTE ON FUNCTION public.fleet_pause_engage(text, text, text) TO PUBLIC;
