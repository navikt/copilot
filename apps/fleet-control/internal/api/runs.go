package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/navikt/copilot/fleet-control/internal/store"
)

// Run API for fleet-runtime (#3812, okter-design part 1, 2 and 14). A worker claims a queued
// kjøring (long-poll), holds its lease by heartbeat and reports how it ended. Every call after the
// claim names the pair (run_uid, lease_id); a pair that is no longer live is 410, and the worker
// stops at once. A kjøring is never retried: it has one lease for life.

const (
	// defaultLeaseTTL is FLEET_RUNTIME_LEASE_TTL when unset.
	defaultLeaseTTL = 60 * time.Second
	// claimWait is the longest a claim waits for a run. It stays below common proxy idle timeouts.
	claimWait = 25 * time.Second
)

// Run end reasons (part 2). A worker may report only the ones in workerReasons; anything else it
// sends becomes HarnessError (#3815 section 10).
const (
	ReasonRunCompleted        = "Completed"
	ReasonRunAwaitingInput    = "AwaitingInput"
	ReasonRunInterrupted      = "Interrupted"
	ReasonRunDeadlineExceeded = "DeadlineExceeded"
	ReasonRunBudgetExceeded   = "BudgetExceeded"
	ReasonRunKillSwitch       = "KillSwitch"
	ReasonRunSandboxRejected  = "SandboxRejected"
	ReasonRunHarnessError     = "HarnessError"
	ReasonRunTokenUnavailable = "TokenUnavailable"
	ReasonRunProfileRevoked   = "ProfileRevoked"
)

// workerReasons: complete takes the Succeeded reasons, fail the failures a worker can see itself.
// DeadlineExceeded, BudgetExceeded, KillSwitch and ProfileRevoked are fleet-control's to decide.
var workerReasons = map[bool]map[string]bool{
	true:  {ReasonRunCompleted: true, ReasonRunAwaitingInput: true},
	false: {ReasonRunInterrupted: true, ReasonRunSandboxRejected: true, ReasonRunHarnessError: true, ReasonRunTokenUnavailable: true},
}

// ClaimRequest is POST /runtime/v1/claim. ClaimToken is chosen by the worker per claim; a retry
// with the same token returns the same lease.
type ClaimRequest struct {
	ClaimToken string `json:"claim_token"`
}

// Lease is the claim response (200). No run: 204 after the long-poll.
//
// Clocks: the worker counts down lease_ttl_seconds from the monotonic time it SENT the request and
// never compares lease_expires_at with its own clock. Any heartbeat answer other than 200 is not an ack.
type Lease struct {
	LeaseID         string    `json:"lease_id"`
	LeaseTTLSeconds int       `json:"lease_ttl_seconds"`
	LeaseExpiresAt  time.Time `json:"lease_expires_at"`
	RunUID          string    `json:"run_uid"`
	SessionUID      string    `json:"session_uid"`
	Namespace       string    `json:"namespace"`
	Session         string    `json:"session"`
	Trigger         string    `json:"trigger"`
	TraceID         string    `json:"trace_id"`
	Deadline        time.Time `json:"deadline"`
	Profile         struct {
		Namespace  string `json:"namespace"`
		Name       string `json:"name"`
		Generation int64  `json:"generation"`
	} `json:"profile"`
	// Message is what the kjøring answers: the agentøkt's first message for a Create run, the user's
	// message for a Message run; null for a Decision run, or after retention nulled it.
	Message json.RawMessage `json:"message"`
	// Resume is set on a Decision run only (part 5 step 6-7): the decision and its reason, and on Approve
	// the stored call the adapter sends first, before the model. Reject carries no toolCall (14.14).
	Resume json.RawMessage `json:"resume,omitempty"`
}

// RunLeaseRequest is POST /runtime/v1/heartbeat.
type RunLeaseRequest struct {
	RunUID  string `json:"run_uid"`
	LeaseID string `json:"lease_id"`
}

// HeartbeatResponse extends the lease, never past the run's deadline. 410 means stop now.
type HeartbeatResponse struct {
	Command         string    `json:"command"`
	LeaseTTLSeconds int       `json:"lease_ttl_seconds"`
	LeaseExpiresAt  time.Time `json:"lease_expires_at"`
}

// FinishRequest is POST /runtime/v1/complete and /runtime/v1/fail. Message is a status line, never content.
type FinishRequest struct {
	RunUID  string `json:"run_uid"`
	LeaseID string `json:"lease_id"`
	Reason  string `json:"reason"`
	Message string `json:"message,omitempty"`
}

const ttlSQL = `GREATEST(0, FLOOR(EXTRACT(EPOCH FROM expires_at - clock_timestamp())))::int`

var (
	claimTokenRegex = regexp.MustCompile(`^[A-Za-z0-9._-]{16,128}$`)
	reasonRegex     = regexp.MustCompile(`^[A-Za-z]{1,64}$`)
	uuidRegex       = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	errNoRun        = errors.New("no run")
	errLeaseGone    = refuse(http.StatusGone, ReasonLeaseEnded, "the kjøring's lease is no longer held; stop now")
)

// killSwitchLock is the advisory lock key: SetKillSwitch holds it exclusively; claim, heartbeat,
// finish, sweep and the budget ledger hold it shared.
//
// Lock order for every transaction that takes more than one: the kill-switch lock, then agent_runs
// rows, then run_leases and agent_sessions rows, then run_budget_reservations and run_budget_calls rows.
// lockRun takes a run's lease before its session; CloseCall's live overrun and Claim take the lease after
// the session. Both orders are safe because each first holds the run's agent_runs row FOR UPDATE, which
// serializes them per run. Budget code takes the session row (lockRunSession) before any reservation or
// call row. A bulk update of agent_sessions locks its rows in uid order.
const killSwitchLock = `hashtextextended('fleet-control/kill-switch', 0)`

// lockSwitchShared takes the kill-switch lock shared for the rest of tx.
func lockSwitchShared(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`)
	return err
}

// runSwitchOn is true when a kill switch covers session alias s.
const runSwitchOn = `EXISTS (SELECT 1 FROM runtime_kill_switches k WHERE k.scope IN ('global', 'team:' || s.namespace))`

// runProfileLive is true while the profile generation session alias s was created under is still
// published, approved, unrevoked, unexpired and every grant live.
const runProfileLive = `EXISTS (` + orderableProfileSQL + `r.namespace = s.profile_namespace AND r.name = s.profile_name
	AND g.generation = s.profile_generation AND ` + profileLiveForPrincipal + `)`

// runStore is implemented by *DB.
type runStore interface {
	Claim(ctx context.Context, runtime, token string, ttl time.Duration) (*Lease, error)
	ActiveLease(ctx context.Context, runUID, leaseID string) (*ActiveLease, error)
	Heartbeat(ctx context.Context, runtime, runUID, leaseID string, ttl time.Duration) (HeartbeatResponse, error)
	Finish(ctx context.Context, runtime, runUID, leaseID string, ok bool, reason, message string) error
}

// runAudit writes one audit row for a run with its agentøkt, run and trace ids (part 14.12).
func runAudit(ctx context.Context, tx pgx.Tx, by caller, action, runUID string, detail map[string]any) error {
	var r store.AuditRow
	if err := tx.QueryRow(ctx, `SELECT s.namespace, s.name, s.uid::text, s.trace_id FROM agent_runs r JOIN agent_sessions s ON s.uid = r.session_uid WHERE r.uid = $1`, runUID).
		Scan(&r.Namespace, &r.Name, &r.SessionUID, &r.TraceID); err != nil {
		return err
	}
	r.Actor, r.ActorKind, r.ActorOid, r.ActorClientID = by.Ident, by.actor().Kind, by.Oid, cmp.Or(by.ClientID, by.Azp)
	r.Action, r.ResourceKind, r.RunUID = action, "AgentRun", runUID
	r.Detail = auditRequestDetail(ctx, detail)
	return store.InsertAudit(ctx, tx, r)
}

var runSystem = caller{Kind: "System", Ident: "fleet-control"}

// endRun ends a live run: state and reason set, lease ended, person token deleted (part 14.16),
// budget reservation settled.
// It reports false when the run had already ended, so two paths never end one run twice.
func endRun(ctx context.Context, tx pgx.Tx, by caller, runUID, state, reason, message string, detail map[string]any) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE agent_runs SET state = $2, reason = $3, message = NULLIF($4, ''), finished_at = now()
		WHERE uid = $1 AND state IN ('Queued', 'Running')`, runUID, state, reason, message)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE run_leases SET ended_at = now() WHERE run_uid = $1 AND ended_at IS NULL`, runUID); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM run_tokens WHERE run_uid = $1`, runUID); err != nil {
		return false, err
	}
	if err := settleRun(ctx, tx, runUID); err != nil {
		return false, err
	}
	if detail == nil {
		detail = map[string]any{}
	}
	detail["state"], detail["reason"] = state, reason
	return true, runAudit(ctx, tx, by, "run_ended", runUID, detail)
}

// SetKillSwitch turns a team or the global kill switch on or off. Turning one on kills every queued
// and running kjøring in scope at once (part 14.16): lease ended, token deleted. While on, no run in
// scope is claimed and a heartbeat or finish on one is 410.
func (d *DB) SetKillSwitch(ctx context.Context, by caller, scope string, on bool, reason string) error {
	team, isTeam := strings.CutPrefix(scope, "team:")
	// ci stops applysets only: the run query below matches global and team scopes, so it kills no kjøring.
	if scope != "global" && scope != "ci" && (!isTeam || team == "") {
		return refuse(http.StatusBadRequest, ReasonBadRequest, "scope must be global, ci or team:<name>")
	}
	by.Kind = by.actor().Kind
	by.ClientID = cmp.Or(by.ClientID, by.Azp)
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+killSwitchLock+`)`); err != nil {
			return err
		}
		var tag pgconn.CommandTag
		var err error
		if on {
			tag, err = tx.Exec(ctx, `INSERT INTO runtime_kill_switches (scope, reason, set_by, set_by_operator) VALUES ($1, $2, $3, true)
				ON CONFLICT (scope) DO UPDATE SET reason = $2, set_by = $3, set_at = now(), set_by_operator = true`, scope, reason, by.Ident)
		} else {
			tag, err = tx.Exec(ctx, `DELETE FROM runtime_kill_switches WHERE scope = $1`, scope)
		}
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if err = store.InsertAudit(ctx, tx, store.AuditRow{Actor: by.Ident, ActorKind: by.Kind, ActorOid: by.Oid, ActorClientID: by.ClientID, Action: "kill_switch", Namespace: team, Name: scope, Detail: map[string]any{"scope": scope, "on": on, "reason": reason}}); err != nil {
			return err
		}
		if !on {
			return nil
		}
		rows, err := tx.Query(ctx, `SELECT r.uid::text FROM agent_runs r JOIN agent_sessions s ON s.uid = r.session_uid
			WHERE r.state IN ('Queued', 'Running') AND ($1 = 'global' OR 'team:' || s.namespace = $1) ORDER BY r.uid FOR UPDATE OF r`, scope)
		if err != nil {
			return err
		}
		uids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, uid := range uids {
			if _, err := endRun(ctx, tx, by, uid, RunKilled, ReasonRunKillSwitch, reason, map[string]any{"kill_switch": scope}); err != nil {
				return err
			}
		}
		return nil
	})
}

// killProfileRuns kills the live runs of every open agentøkt under profile ns/name and closes those
// agentøkter: a revoked or changed profile ends them (part 2, ProfileRevoked/ProfileChanged).
func killProfileRuns(ctx context.Context, tx pgx.Tx, c caller, ns, name, closedReason string) error {
	// Callers take it before the profile row; taking it again here is a no-op and covers any new caller.
	if err := lockSwitchShared(ctx, tx); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT r.uid::text FROM agent_runs r JOIN agent_sessions s ON s.uid = r.session_uid
		WHERE s.profile_namespace = $1 AND s.profile_name = $2 AND r.state IN ('Queued', 'Running') ORDER BY r.uid FOR UPDATE OF r`, ns, name)
	if err != nil {
		return err
	}
	uids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	// Every session of the profile in uid order before endRun locks them one by one in run order.
	if _, err = tx.Exec(ctx, `SELECT 1 FROM agent_sessions WHERE profile_namespace = $1 AND profile_name = $2 ORDER BY uid FOR UPDATE`, ns, name); err != nil {
		return err
	}
	for _, uid := range uids {
		if _, endErr := endRun(ctx, tx, c, uid, RunKilled, closedReason, "", map[string]any{"agentProfile": ns + "/" + name}); endErr != nil {
			return endErr
		}
	}
	rows, err = tx.Query(ctx, `WITH open AS (SELECT uid FROM agent_sessions WHERE profile_namespace = $1 AND profile_name = $2 AND closed_at IS NULL
			ORDER BY uid FOR UPDATE)
		UPDATE agent_sessions s SET closed_at = now(), closed_reason = $3 FROM open WHERE s.uid = open.uid RETURNING s.uid::text`, ns, name, closedReason)
	if err != nil {
		return err
	}
	closed, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, uid := range closed {
		if err = closeSessionExtras(ctx, tx, c, uid, closedReason); err != nil {
			return err
		}
	}
	return nil
}

// Claim leases the oldest claimable run of the teams runtime's approved RuntimeBinding names. A
// repeated token returns the lease it got first; concurrent claims never share a run (SKIP LOCKED),
// and the unique index on run_leases (run_uid) is the backstop.
func (d *DB) Claim(ctx context.Context, runtime, token string, ttl time.Duration) (*Lease, error) {
	if l, err := d.leaseByToken(ctx, runtime, token); err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return l, err
	}
	if _, err := d.SweepLeases(ctx); err != nil {
		return nil, err
	}
	overBudget := false
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		// Serialise claims per token so a racing twin cannot skip-lock past the oldest run.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1 || '/' || $2, 0))`, runtime, token); err != nil {
			return err
		}
		var leased bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM run_leases WHERE runtime = $1 AND claim_token = $2)`, runtime, token).Scan(&leased); err != nil || leased {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
			return err
		}
		var teams []string
		err := tx.QueryRow(ctx, `SELECT teams FROM runtime_bindings WHERE client_id = $1 AND state = 'approved' FOR SHARE`, runtime).Scan(&teams)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoBinding
		}
		if err != nil {
			return err
		}
		var uid string
		err = tx.QueryRow(ctx, `SELECT r.uid::text FROM agent_runs r JOIN agent_sessions s ON s.uid = r.session_uid
			WHERE r.state = 'Queued' AND s.closed_at IS NULL AND NOT `+sessionExpiredSQL+` AND s.namespace = ANY($1) AND r.deadline > clock_timestamp()
			  AND NOT `+runSwitchOn+` AND `+runProfileLive+`
			ORDER BY r.created_at, r.uid LIMIT 1 FOR UPDATE OF r SKIP LOCKED`, teams).Scan(&uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoRun
		}
		if err != nil {
			return err
		}
		by := caller{Kind: "Application", Ident: runtime}
		// A run whose MCP cutoff (token expiry minus 2 min) has passed while queued is never leased.
		var cutoffPassed bool
		if err = tx.QueryRow(ctx, `SELECT mcp_until IS NOT NULL AND mcp_until <= clock_timestamp() FROM agent_runs WHERE uid = $1`, uid).Scan(&cutoffPassed); err != nil {
			return err
		}
		if cutoffPassed {
			overBudget = true
			_, err = endRun(ctx, tx, by, uid, RunFailed, ReasonRunTokenUnavailable, "", map[string]any{"cause": "mcp_cutoff_passed"})
			return err
		}
		// Budget before the lease: a run with nothing left is killed without consuming the claim token.
		var leaseID string
		if err = tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&leaseID); err != nil {
			return err
		}
		var ok bool
		ok, err = reserveRun(ctx, tx, by, uid, leaseID)
		if err != nil || !ok {
			overBudget = err == nil
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO run_leases (lease_id, run_uid, runtime, claim_token, expires_at)
			SELECT $5::uuid, $1, $2, $3, LEAST(clock_timestamp() + $4 * interval '1 millisecond', r.deadline) FROM agent_runs r WHERE r.uid = $1`,
			uid, runtime, token, ttl.Milliseconds(), leaseID); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE agent_runs SET state = 'Running', started_at = now() WHERE uid = $1`, uid); err != nil {
			return err
		}
		err = runAudit(ctx, tx, by, "run_claimed", uid, map[string]any{"lease_id": leaseID})
		return err
	})
	if err == nil && overBudget {
		return nil, errNoRun // ended (budget or MCP cutoff) and committed; the worker claims again
	}
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
		return d.leaseByToken(ctx, runtime, token)
	}
	if err != nil {
		return nil, err
	}
	return d.leaseByToken(ctx, runtime, token)
}

// leaseByToken answers a repeated claim. A lease that has ended, expired, or whose run is no longer
// Running is 410, as in heartbeat and finish.
func (d *DB) leaseByToken(ctx context.Context, runtime, token string) (*Lease, error) {
	var l Lease
	var message *string
	var in storedResume
	var live, served bool
	err := d.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runtime_bindings b WHERE b.client_id = l.runtime AND b.state = 'approved' AND s.namespace = ANY(b.teams)),
		l.ended_at IS NULL AND l.expires_at > clock_timestamp() AND r.state = 'Running' AND s.closed_at IS NULL AND NOT `+sessionExpiredSQL+` AND NOT `+runSwitchOn+` AND `+runProfileLive+`,
		l.lease_id::text, `+strings.ReplaceAll(ttlSQL, "expires_at", "l.expires_at")+`, l.expires_at, r.uid::text, s.uid::text, s.namespace, s.name, r.trigger, s.trace_id, r.deadline,
		s.profile_namespace, s.profile_name, s.profile_generation, (CASE r.trigger WHEN 'Create' THEN s.message
			WHEN 'Message' THEN (SELECT jsonb_build_object('text', e.data->>'text') FROM agent_session_events e
				WHERE e.session_uid = s.uid AND e.run_uid = r.uid AND e.type = 'message.completed' AND e.source = 'Fleet' AND e.data->>'role' = 'user' ORDER BY e.id LIMIT 1) END)::text,
		i.id::text, i.decision, i.decision_reason, i.server, i.route, i.tool, i.arguments
		FROM run_leases l JOIN agent_runs r ON r.uid = l.run_uid JOIN agent_sessions s ON s.uid = r.session_uid
		LEFT JOIN agent_input_requests i ON r.trigger = 'Decision' AND i.id = r.input_request AND i.approved_for_run = r.uid
		WHERE l.runtime = $1 AND l.claim_token = $2`, runtime, token).
		Scan(&served, &live, &l.LeaseID, &l.LeaseTTLSeconds, &l.LeaseExpiresAt, &l.RunUID, &l.SessionUID, &l.Namespace, &l.Session, &l.Trigger, &l.TraceID, &l.Deadline,
			&l.Profile.Namespace, &l.Profile.Name, &l.Profile.Generation, &message, &in.ID, &in.Decision, &in.Reason, &in.Server, &in.Route, &in.Tool, &in.Arguments)
	if err != nil {
		return nil, err
	}
	if !served {
		return nil, errNoBinding
	}
	if !live {
		return nil, errLeaseGone
	}
	if message != nil {
		l.Message = json.RawMessage(*message)
	}
	if in.ID != nil {
		if l.Resume, err = in.marshal(); err != nil {
			return nil, err
		}
	}
	return &l, nil
}

// runEnd is what lockRun found that ends the run instead of the caller's request.
type runEnd struct{ state, reason, message string }

// lockRun locks the live pair (runUID, leaseID) of runtime and its run for the rest of tx. Any other
// pair, an ended or expired lease, or a run past its deadline is errLeaseGone. A kill switch in scope
// or a dead profile returns the end the run must take instead.
func (d *DB) lockRun(ctx context.Context, tx pgx.Tx, runtime, runUID, leaseID string) (*runEnd, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
		return nil, err
	}
	var team, state string
	var ended *time.Time
	err := tx.QueryRow(ctx, `SELECT s.namespace, r.state, l.ended_at FROM agent_runs r JOIN run_leases l ON l.run_uid = r.uid JOIN agent_sessions s ON s.uid = r.session_uid
		WHERE r.uid = $1::uuid AND l.lease_id = $2::uuid AND l.runtime = $3 FOR UPDATE OF r, l`, runUID, leaseID, runtime).Scan(&team, &state, &ended)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errLeaseGone
	}
	if err != nil {
		return nil, err
	}
	if err := lockBinding(ctx, tx, runtime, team); err != nil {
		return nil, err
	}
	// After the lock and on the wall clock: now() is fixed at transaction start.
	var expired, live bool
	var switchReason *string
	if err := tx.QueryRow(ctx, `SELECT l.expires_at <= clock_timestamp() OR r.deadline <= clock_timestamp() OR s.closed_at IS NOT NULL OR `+sessionExpiredSQL+`, `+runProfileLive+`,
		(SELECT k.reason FROM runtime_kill_switches k WHERE k.scope IN ('global', 'team:' || s.namespace) ORDER BY k.scope = 'global' LIMIT 1)
		FROM agent_runs r JOIN run_leases l ON l.run_uid = r.uid JOIN agent_sessions s ON s.uid = r.session_uid WHERE r.uid = $1::uuid`, runUID).Scan(&expired, &live, &switchReason); err != nil {
		return nil, err
	}
	if ended != nil || expired || state != RunRunning {
		return nil, errLeaseGone
	}
	switch {
	case switchReason != nil:
		return &runEnd{RunKilled, ReasonRunKillSwitch, *switchReason}, nil
	case !live:
		return &runEnd{RunKilled, ReasonRunProfileRevoked, ""}, nil
	}
	return nil, nil
}

// afterHeartbeatLock is a test seam: it runs between the lease check and the renewal.
var afterHeartbeatLock = func(context.Context, pgx.Tx) {}

// Heartbeat extends a held lease up to the run's deadline. A kill switch in scope or a dead profile
// ends the run in the same transaction and answers 410.
func (d *DB) Heartbeat(ctx context.Context, runtime, runUID, leaseID string, ttl time.Duration) (HeartbeatResponse, error) {
	out := HeartbeatResponse{Command: "continue"}
	var gone bool
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		end, err := d.lockRun(ctx, tx, runtime, runUID, leaseID)
		if err != nil {
			return err
		}
		if end != nil {
			gone = true
			_, err = endRun(ctx, tx, caller{Kind: "Application", Ident: runtime}, runUID, end.state, end.reason, end.message, map[string]any{"lease_id": leaseID})
			return err
		}
		afterHeartbeatLock(ctx, tx)
		// shortcut: a plain extension is not audited (one row per heartbeat); claim and end are.
		err = tx.QueryRow(ctx, `UPDATE run_leases l SET expires_at = LEAST(clock_timestamp() + $2 * interval '1 millisecond', r.deadline)
			FROM agent_runs r WHERE l.lease_id = $1::uuid AND r.uid = l.run_uid AND l.ended_at IS NULL AND l.expires_at > clock_timestamp() RETURNING l.expires_at, `+strings.ReplaceAll(ttlSQL, "expires_at", "l.expires_at"),
			leaseID, ttl.Milliseconds()).Scan(&out.LeaseExpiresAt, &out.LeaseTTLSeconds)
		if errors.Is(err, pgx.ErrNoRows) {
			return errLeaseGone
		}
		return err
	})
	if err == nil && gone {
		err = errLeaseGone
	}
	return out, err
}

// Finish ends a held lease with the worker's outcome. A reason outside the catalogue becomes
// HarnessError; a kill switch or dead profile outranks what the worker reported.
func (d *DB) Finish(ctx context.Context, runtime, runUID, leaseID string, ok bool, reason, message string) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		end, err := d.lockRun(ctx, tx, runtime, runUID, leaseID)
		if err != nil {
			return err
		}
		detail := map[string]any{"lease_id": leaseID, "reported_ok": ok, "reported_reason": reason}
		if end == nil {
			end = &runEnd{RunFailed, reason, message}
			switch {
			case !workerReasons[ok][reason]:
				end.reason = ReasonRunHarnessError
			case ok:
				end.state = RunSucceeded
			}
		}
		_, err = endRun(ctx, tx, caller{Kind: "Application", Ident: runtime}, runUID, end.state, end.reason, end.message, detail)
		return err
	})
}

// SweepLeases ends runs whose lease expired without a heartbeat (Interrupted) or whose deadline
// passed (DeadlineExceeded), queued ones included. SKIP LOCKED lets replicas sweep at once.
func (d *DB) SweepLeases(ctx context.Context) (int, error) {
	var n int
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT r.uid::text, r.deadline <= clock_timestamp(), l.lease_id::text, COALESCE(l.runtime, '') FROM agent_runs r LEFT JOIN run_leases l ON l.run_uid = r.uid AND l.ended_at IS NULL
			WHERE (r.state = 'Running' AND (l.lease_id IS NULL OR l.expires_at <= clock_timestamp() OR r.deadline <= clock_timestamp()))
			   OR (r.state = 'Queued' AND r.deadline <= clock_timestamp())
			ORDER BY r.uid FOR UPDATE OF r SKIP LOCKED`)
		if err != nil {
			return err
		}
		type expired struct {
			uid, runtime string
			lease        *string
			overdue      bool
		}
		all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (expired, error) {
			var e expired
			return e, row.Scan(&e.uid, &e.overdue, &e.lease, &e.runtime)
		})
		if err != nil {
			return err
		}
		for _, e := range all {
			reason := ReasonRunInterrupted
			if e.overdue {
				reason = ReasonRunDeadlineExceeded
			}
			// As fleet-control: the security_incident criterion counts only a runtime's own requests.
			ended, err := endRun(ctx, tx, runSystem, e.uid, RunFailed, reason, "", map[string]any{"lease_id": e.lease, "runtime": e.runtime})
			if err != nil {
				return err
			}
			if ended {
				n++
			}
		}
		return nil
	})
	return n, err
}

// ActiveLease is the gateway's lease lookup for the pair (runUID, leaseID): 404 for any pair that is
// not live (unknown, stale after 410, under a kill switch, profile or binding gone), one answer for all.
// An empty leaseID takes the run's one lease.
func (d *DB) ActiveLease(ctx context.Context, runUID, leaseID string) (*ActiveLease, error) {
	from := liveLeaseFrom
	if leaseID == "" {
		from = strings.Replace(from, "l.lease_id = $2::uuid", "$2::text = ''", 1)
	}
	var l ActiveLease
	var grants string
	err := d.pool.QueryRow(ctx, `SELECT ru.uid::text, s.uid::text, s.namespace, l.lease_id::text, s.trace_id, l.expires_at, `+strings.ReplaceAll(ttlSQL, "expires_at", "l.expires_at")+`,
		CASE WHEN s.person_oid IS NULL THEN 'Autonomous' ELSE 'Delegated' END, s.profile_namespace, s.profile_name, s.profile_generation,
		(SELECT pr.uid::text FROM agent_profile_resources pr WHERE pr.namespace = s.profile_namespace AND pr.name = s.profile_name),
		(SELECT COALESCE(pg.spec->'grants', '[]') FROM agent_profile_generations pg WHERE pg.namespace = s.profile_namespace
		   AND pg.name = s.profile_name AND pg.generation = s.profile_generation)::text
		`+from, runUID, leaseID).
		Scan(&l.RunUID, &l.SessionUID, &l.Team, &l.LeaseID, &l.TraceID, &l.LeaseExpiresAt, &l.LeaseTTLSeconds,
			&l.Principal, &l.Profile.Namespace, &l.Profile.Name, &l.Profile.Generation, &l.Profile.UID, &grants)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errV1NotFound
	}
	if err != nil {
		return nil, err
	}
	var spec []AgentGrantV1
	if err := json.Unmarshal([]byte(grants), &spec); err != nil {
		return nil, fmt.Errorf("profile grants of run %s: %w", runUID, err)
	}
	l.Grants, l.PolicyVersion = make([]LeaseGrant, 0, len(spec)), leasePolicyVersion
	for _, g := range spec {
		risk, approval := strings.ToLower(g.MaxRisk), ApprovalRequired
		// shortcut: approval derives from maxRisk (read = None) until AgentProfile grants carry their own approval field.
		if risk == "read" {
			approval = ApprovalNone
		}
		l.Grants = append(l.Grants, LeaseGrant{Route: g.ServerRef.key(), Tools: g.AllowedTools, MaxRisk: risk, Approval: approval})
	}
	return &l, nil
}

// storedResume is a Decision run's input request as leaseByToken reads it.
type storedResume struct {
	ID, Decision, Reason, Server, Route, Tool, Arguments *string
}

// marshal builds resume in Go, not with jsonb: the arguments go out as the exact canonical bytes the
// approval's hash covers (part 14.2). Only Approve carries toolCall (14.14).
func (in storedResume) marshal() (json.RawMessage, error) {
	type toolCall struct {
		Server    string          `json:"server"`
		Route     string          `json:"route"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	r := struct {
		InputRequest string    `json:"inputRequest"`
		Decision     string    `json:"decision,omitempty"`
		Reason       string    `json:"reason,omitempty"`
		ToolCall     *toolCall `json:"toolCall,omitempty"`
	}{InputRequest: *in.ID}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	r.Decision, r.Reason = str(in.Decision), str(in.Reason)
	if r.Decision == "Approve" {
		r.ToolCall = &toolCall{Server: str(in.Server), Route: str(in.Route), Tool: str(in.Tool), Arguments: json.RawMessage(str(in.Arguments))}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	// Marshal would rewrite <, > and & inside the arguments.
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}
