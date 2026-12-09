-- Break-glass without its own role (copilot-intern plan/break-glass-uten-rolle.md, F182).
-- fleet_pause_engage is SECURITY DEFINER with EXECUTE to PUBLIC, but it lets in only a login that already
-- holds every table privilege it uses: it grants nothing new, it gives one locked, audited path. In Nais
-- that is a personal write or admin login. The login is checked, not SET ROLE: inside a definer the active
-- role is the owner. Call it in autocommit (no BEGIN): an open transaction holds the kill-switch lock and
-- shows nothing to anyone else until it commits.
-- fleet_break_glass_engage stays for the rollback window: an older image still revokes on it at start.
CREATE OR REPLACE FUNCTION public.fleet_pause_engage(p_scope TEXT, p_ident TEXT, p_reason TEXT) RETURNS INT
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp SET lock_timeout = '10s' AS $$
DECLARE
    v_team TEXT;
    v_reason TEXT;
    v_killed INT;
    v_sessions UUID[];
    v_uid UUID;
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
    FOR v_uid IN
        WITH l AS (
            SELECT s.uid FROM public.agent_sessions s
            WHERE s.uid = ANY (v_sessions) AND s.closed_at IS NULL
              AND (SELECT COALESCE(SUM(COALESCE(b.settled_micro_usd, b.reserved_micro_usd)), 0) FROM public.run_budget_reservations b WHERE b.session_uid = s.uid)
                  >= CASE s.purpose WHEN 'Production' THEN 25000000 ELSE 0 END
              AND NOT EXISTS (SELECT 1 FROM public.agent_runs r WHERE r.session_uid = s.uid AND r.state IN ('Queued', 'Running'))
            ORDER BY s.uid FOR UPDATE
        )
        UPDATE public.agent_sessions s SET closed_at = now(), closed_reason = 'BudgetExceeded' FROM l WHERE s.uid = l.uid RETURNING s.uid
    LOOP
        UPDATE public.agent_input_requests SET state = 'Expired' WHERE session_uid = v_uid AND state = 'Pending';
        WITH n AS (UPDATE public.agent_sessions SET last_event_id = last_event_id + 1 WHERE uid = v_uid RETURNING last_event_id)
        INSERT INTO public.agent_session_events (session_uid, id, type, source, data)
            SELECT v_uid, n.last_event_id, 'session.closed', 'Fleet', jsonb_build_object('reason', 'BudgetExceeded') FROM n;
    END LOOP;
    RETURN v_killed;
END $$;
-- CREATE OR REPLACE keeps the ACL, so this is a no-op on a rerun. Lookup of functions and operators
-- never uses pg_temp, so the unqualified built-ins above resolve in pg_catalog (tested).
GRANT EXECUTE ON FUNCTION public.fleet_pause_engage(text, text, text) TO PUBLIC;

-- The old function is the owner's only: a grant an older release made to fleet_break_glass (and on from
-- there) goes, so no path skips the gate above. An old replica restarting during rollout may grant it again
-- to a NOLOGIN fleet_break_glass; the next start of this release does not, and the role has no members by default.
REVOKE ALL ON FUNCTION public.fleet_break_glass_engage(text, text, text) FROM PUBLIC;
DO $$
DECLARE r RECORD;
BEGIN
    FOR r IN SELECT DISTINCT a.grantee FROM pg_proc p, aclexplode(p.proacl) a
             WHERE p.oid = 'public.fleet_break_glass_engage(text, text, text)'::regprocedure AND a.grantee <> 0 AND a.grantee <> p.proowner
    LOOP
        EXECUTE format('REVOKE ALL ON FUNCTION public.fleet_break_glass_engage(text, text, text) FROM %I CASCADE', pg_get_userbyid(r.grantee));
    END LOOP;
END $$;

-- The status trigger is a definer too: no public on its path, the table named in full, and it acts only for
-- audit_events, so a trigger on a caller's own table cannot write resource_status.
CREATE OR REPLACE FUNCTION public.audit_events_track_status() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    IF TG_RELID <> 'public.audit_events'::regclass THEN
        RAISE EXCEPTION 'audit_events_track_status runs only on public.audit_events';
    END IF;
    INSERT INTO public.resource_status (namespace, name, kind, action, at, by_role)
    -- now(), not NEW.at: a future at from an insert must not pin the row.
    VALUES (NEW.namespace, NEW.name, COALESCE(NEW.resource_kind, ''), NEW.action, now(), COALESCE(NEW.detail->>'by', ''))
    ON CONFLICT (namespace, name, kind, action) DO UPDATE
        SET at = EXCLUDED.at, by_role = EXCLUDED.by_role
        WHERE EXCLUDED.at >= resource_status.at;
    RETURN NULL;
END;
$$;
