package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/navikt/copilot/fleet-control/internal/auth"
	"github.com/navikt/copilot/fleet-control/internal/store"
)

// Job API for fleet-runtime (#2689). The contract is the request and
// response types below; README.md describes the routes.
//
// fleet-runtime has no inbound surface. It claims a job (long-poll), holds
// the lease by heartbeat, and stops the job itself when the heartbeat
// response says cancel or kill, or when no heartbeat has been acknowledged
// before lease_expires_at. fleet-control expires the lease at the same time,
// so a lost connection stops the job on both sides.

const (
	// defaultLeaseTTL is FLEET_RUNTIME_LEASE_TTL when unset.
	defaultLeaseTTL = 60 * time.Second
	// defaultMaxRuntime is FLEET_RUNTIME_MAX_JOB_RUNTIME when unset. The
	// design names no value; the migration backfills with the same hour.
	defaultMaxRuntime = time.Hour
	// reasonMaxRuntime is the result code of a job ended by its deadline.
	reasonMaxRuntime = "max_runtime_exceeded"
	// codeSandboxRejected on /runtime/v1/fail means the sandbox refused or stopped the actor (#3566).
	codeSandboxRejected = "sandbox_rejected"
	// claimWait is the longest a claim waits for a job. It stays below common
	// proxy idle timeouts; the server sets no WriteTimeout, so nothing cuts it.
	claimWait = 25 * time.Second
	// maxParams bounds a job's params: a job carries a reference to its work,
	// not the work itself.
	maxParams = 16 << 10
)

// Commands a heartbeat delivers.
const (
	cmdContinue = "continue"
	cmdCancel   = "cancel"
	cmdKill     = "kill"
)

// ClaimRequest is POST /runtime/v1/claim. ClaimToken is chosen by the
// runtime per attempt; a retry with the same token returns the same lease.
type ClaimRequest struct {
	ClaimToken string `json:"claim_token"`
}

// Clocks: the runtime must not compare lease_expires_at with its own clock.
// Its local deadline is the monotonic time it SENT the request plus
// lease_ttl_seconds, so time spent in transit only shortens the lease. Any
// heartbeat answer other than 200, a timeout, a network error, or an answer
// that arrives after the local deadline is not an ack: the deadline stays,
// and the job stops when it passes. Each heartbeat request is bounded by the
// time left.

// Lease is the claim response (200). No job: 204 after the long-poll.
type Lease struct {
	LeaseID string `json:"lease_id"`
	// LeaseTTLSeconds is what the runtime counts down (see above).
	LeaseTTLSeconds int `json:"lease_ttl_seconds"`
	// LeaseExpiresAt is fleet-control's clock, for information only.
	LeaseExpiresAt time.Time       `json:"lease_expires_at"`
	JobID          int64           `json:"job_id"`
	Team           string          `json:"team"`
	Kind           string          `json:"kind"`
	Params         json.RawMessage `json:"params"`
	Attempt        int             `json:"attempt"`
}

// ActiveLease is the live lease of one job attempt, for the Vertex proxy (#3575). It carries no claim token.
// WorkloadClientID is the client id the app's job was ordered with, from the job row, never from the
// caller; null for a person's job from my-copilot (#3756).
type ActiveLease struct {
	JobID            int64     `json:"job_id"`
	Team             string    `json:"team"`
	Attempt          int       `json:"attempt"`
	LeaseID          string    `json:"lease_id"`
	WorkloadClientID *string   `json:"workload_client_id"`
	LeaseTTLSeconds  int       `json:"lease_ttl_seconds"`
	LeaseExpiresAt   time.Time `json:"lease_expires_at"`
	// Command is continue or cancel (kill never matches). The Vertex proxy starts no call while it is cancel (#3369).
	Command string `json:"command"`
	// Principal, Profile and Grants come from the job row and its pinned profile generation, read in the
	// same statement as the lease, so fleet-gateway never pairs a live lease with other grants (#3768).
	Principal string       `json:"principal"`
	Profile   LeaseProfile `json:"profile"`
	Grants    []LeaseGrant `json:"grants"`
}

// LeaseProfile is the AgentProfile generation a job was ordered under.
type LeaseProfile struct {
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Generation int    `json:"generation"`
	// UID is the profile resource's uid; a profile deleted and created again gets a new one (#3745).
	UID string `json:"uid"`
}

// LeaseGrant is one MCP grant of that generation: route "<namespace>/<name>", its tools and max_risk (lower case).
type LeaseGrant struct {
	Route   string   `json:"route"`
	Tools   []string `json:"tools"`
	MaxRisk string   `json:"max_risk"`
}

// HeartbeatRequest is POST /runtime/v1/heartbeat.
type HeartbeatRequest struct {
	LeaseID string `json:"lease_id"`
}

// HeartbeatResponse carries the command. continue extends the lease, but
// never past the job's deadline (max runtime from the first claim). cancel
// asks the runtime to stop and report; the lease then runs for at most one
// TTL from the first delivery and is never extended past it. kill means stop
// now: the lease has ended (TTL 0). 410 Gone means the lease is no longer
// held: stop at once.
type HeartbeatResponse struct {
	Command         string    `json:"command"`
	LeaseTTLSeconds int       `json:"lease_ttl_seconds"`
	LeaseExpiresAt  time.Time `json:"lease_expires_at"`
}

// ttlSQL is the lease's remaining whole seconds, rounded down.
const ttlSQL = `GREATEST(0, FLOOR(EXTRACT(EPOCH FROM expires_at - clock_timestamp())))::int`

// FinishRequest is POST /runtime/v1/complete and /runtime/v1/fail. The
// summary is a status, never the job's content.
type FinishRequest struct {
	LeaseID string `json:"lease_id"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

var (
	claimTokenRegex = regexp.MustCompile(`^[A-Za-z0-9._-]{16,128}$`)
	codeRegex       = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
	uuidRegex       = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// jobStore is implemented by *DB.
type jobStore interface {
	SetJobCommand(ctx context.Context, by caller, team string, id int64, cmd, reason string) error
	Claim(ctx context.Context, runtime, token string, ttl time.Duration) (*Lease, error)
	ActiveLease(ctx context.Context, team string, jobID int64, attempt int) (*ActiveLease, error)
	Heartbeat(ctx context.Context, runtime, leaseID string, ttl time.Duration) (HeartbeatResponse, error)
	Finish(ctx context.Context, runtime, leaseID string, ok bool, code, message string) error
}

// jobAuditRow keeps NAVident, kind, oid and client ID in their own columns
// (#2763); a caller without an oid (a runtime) leaves it empty.
func jobAuditRow(by caller, action, team string, id int64, detail any) store.AuditRow {
	return store.AuditRow{Actor: by.Ident, ActorKind: by.Kind, ActorOid: by.Oid, ActorClientID: by.ClientID, Action: action, Namespace: team, Name: "job/" + strconv.FormatInt(id, 10), Detail: detail}
}

func jobAudit(ctx context.Context, tx pgx.Tx, by caller, action, team string, id int64, detail map[string]any) error {
	return store.InsertAudit(ctx, tx, jobAuditRow(by, action, team, id, auditRequestDetail(ctx, detail)))
}

// Stop causes: the reason on a stopped job's true condition (#3757).
const (
	stopCancelled       = "Cancelled"
	stopKilled          = "Killed"
	stopKillSwitch      = "KillSwitch"
	stopSandboxRejected = "SandboxRejected"
	stopBudgetExceeded  = "BudgetExceeded"
	stopDeadline        = "DeadlineExceeded"
	stopProfileNotLive  = "ProfileNotLive"
)

// How a new stop stamp meets an existing one: keepAny keeps any earlier stamp, keepKill keeps
// only an earlier kill (a kill outranks a cancel), stampAlways replaces it (the job's end state follows it).
const (
	keepAny     = "IS NOT NULL"
	keepKill    = "->>'kill' = 'true'"
	stampAlways = "IS NULL AND false"
)

// stopSet is the SET clause recording why job alias a stopped. Every other argument is an SQL
// expression; kind, by and client name the actor (by is the ident or app, never sent).
func stopSet(a, keep, cause, kind, by, client, message string, kill bool) string {
	return fmt.Sprintf(`stop = CASE WHEN %[1]s.stop %[2]s THEN %[1]s.stop ELSE jsonb_strip_nulls(jsonb_build_object('cause', %[3]s::text, 'kind', %[4]s::text, 'by', %[5]s::text, 'client', NULLIF(%[6]s::text, ''), 'message', NULLIF(%[7]s::text, ''), 'kill', %[8]t)) END`, a, keep, cause, kind, by, client, message, kill)
}

// systemStop is stopSet for fleet-control itself.
func systemStop(a, keep, cause, message string, kill bool) string {
	return stopSet(a, keep, "'"+cause+"'", "'System'", "'fleet-control'", "''", message, kill)
}

// switchReason is the reason of the kill switch in scope for job alias a, the team's before the global one.
func switchReason(a string) string {
	return `(SELECT k.reason FROM runtime_kill_switches k WHERE k.scope IN ('global', 'team:' || ` + a + `.team) ORDER BY k.scope = 'global' LIMIT 1)`
}

// stampStop records a stop fleet-control decided after the job's state changed; message is plain text.
func stampStop(ctx context.Context, tx pgx.Tx, id int64, keep, cause, message string, kill bool) error {
	_, err := tx.Exec(ctx, `UPDATE runtime_jobs j SET `+systemStop("j", keep, cause, "$2", kill)+` WHERE j.id = $1`, id, message)
	return err
}

// SetJobCommand cancels or kills one job. A queued job stops at once; a
// leased one gets the command on its next heartbeat.
func (d *DB) SetJobCommand(ctx context.Context, by caller, team string, id int64, cmd, reason string) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		var state, before string
		err := tx.QueryRow(ctx, `SELECT state, command FROM runtime_jobs WHERE id = $1 AND team = $2 FOR UPDATE`, id, team).Scan(&state, &before)
		if errors.Is(err, pgx.ErrNoRows) {
			return refuse(http.StatusNotFound, ReasonNotFound, "job not found")
		}
		if err != nil {
			return err
		}
		next := state
		switch state {
		case "queued":
			next = map[string]string{cmdCancel: "cancelled", cmdKill: "killed"}[cmd]
		case "leased":
			if before == cmdKill {
				return refuse(http.StatusConflict, ReasonAlreadyKilling, "job is already being killed")
			}
		default:
			return refuse(http.StatusConflict, ReasonJobNotActive, "job is %s", state)
		}
		keep, cause := keepAny, stopCancelled
		if cmd == cmdKill {
			keep, cause = keepKill, stopKilled
		}
		if _, err := tx.Exec(ctx, `UPDATE runtime_jobs j SET command = $2, state = $3, updated_at = now(), `+stopSet("j", keep, "$4", "$5", "$6", "$7", "$8", cmd == cmdKill)+` WHERE id = $1`,
			id, cmd, next, cause, cmp.Or(by.Kind, "User"), by.Ident, by.ClientID, reason); err != nil {
			return err
		}
		return jobAudit(ctx, tx, by, "job_"+cmd, team, id, map[string]any{"before": state, "after": next, "reason": reason})
	})
}

// killSwitchLock is the advisory lock key: SetKillSwitch holds it
// exclusively; job insert, claim, lease expiry and the budget ledger hold it shared.
//
// Lock order, for every transaction that takes more than one of these: the kill-switch
// lock, then runtime_jobs rows (by id), then runtime_budget_reservations rows. A path
// that skips a level still takes the rest in this order, so no two paths wait on each
// other in a cycle (TestRealPostgresBudgetLockOrder).
const killSwitchLock = `hashtextextended('fleet-control/kill-switch', 0)`

// SetKillSwitch turns a team or the global kill switch on or off. Turning a
// switch on cancels queued jobs in scope with an audit row each; while on,
// no job in scope is created or claimed and leased ones are killed on
// heartbeat, finish or lease expiry.
func (d *DB) SetKillSwitch(ctx context.Context, by caller, scope string, on bool, reason string) error {
	team, isTeam := strings.CutPrefix(scope, "team:")
	if scope != "global" && (!isTeam || team == "") {
		return refuse(http.StatusBadRequest, ReasonBadRequest, "scope must be global or team:<name>")
	}
	// Audit rows name the actor kind and the client that carried the token.
	by.Kind = by.actor().Kind
	by.ClientID = cmp.Or(by.ClientID, by.Azp)
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(`+killSwitchLock+`)`); err != nil {
			return err
		}
		var tag pgconn.CommandTag
		var err error
		if on {
			// set_by_operator stays true until a migration drops it with the break-glass function.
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
		type cancelledJob struct {
			id   int64
			team string
		}
		rows, err := tx.Query(ctx, `UPDATE runtime_jobs j SET state = 'cancelled', command = 'cancel', updated_at = now(), `+systemStop("j", keepAny, stopKillSwitch, "$2", false)+`
			WHERE id IN (SELECT id FROM runtime_jobs WHERE state = 'queued' AND ($1 = 'global' OR 'team:' || team = $1) ORDER BY id FOR UPDATE)
			RETURNING id, team`, scope, reason)
		if err != nil {
			return err
		}
		jobs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (cancelledJob, error) {
			var j cancelledJob
			return j, row.Scan(&j.id, &j.team)
		})
		if err != nil {
			return err
		}
		detail, err := json.Marshal(map[string]any{"before": "queued", "after": "cancelled", "kill_switch": scope, "reason": reason})
		if err != nil {
			return err
		}
		audits := make([]store.AuditRow, len(jobs))
		for i, j := range jobs {
			audits[i] = jobAuditRow(by, "job_cancel", j.team, j.id, json.RawMessage(detail))
		}
		return store.InsertAudits(ctx, tx, audits)
	})
}

// deadline is job alias j's effective deadline: the stored one, or for a job
// claimed by an older replica during rollout, its first lease plus the max
// runtime. Every deadline check uses this, so a missing value never means
// "no limit" or a fresh budget. A job never leased has none.
func (d *DB) deadline(j string) string {
	// A job never claimed has no leases: skip the lease scan (claim sweeps every queued job).
	return fmt.Sprintf(`CASE WHEN %[1]s.attempts = 0 THEN %[1]s.deadline_at ELSE COALESCE(%[1]s.deadline_at, (SELECT min(fl.created_at) FROM runtime_leases fl WHERE fl.job_id = %[1]s.id) + interval '%[2]d milliseconds') END`, j, d.maxRuntimeOrDefault().Milliseconds())
}

// expireLeases ends leases past expiry. Their jobs go back to the queue or
// fail per on_expiry; a job with a pending cancel or kill, an active kill
// switch, or a dead profile does not return.
func (d *DB) expireLeases(ctx context.Context, tx pgx.Tx) (int, error) {
	rows, err := tx.Query(ctx, `UPDATE runtime_leases SET ended_at = now()
		WHERE id IN (SELECT l.id FROM runtime_leases l WHERE l.ended_at IS NULL AND (l.expires_at <= clock_timestamp()
			OR EXISTS (SELECT 1 FROM runtime_jobs j WHERE j.id = l.job_id AND `+d.deadline("j")+` <= clock_timestamp())) FOR UPDATE OF l SKIP LOCKED)
		RETURNING id::text, job_id, runtime`)
	if err != nil {
		return 0, err
	}
	type expired struct {
		lease, runtime string
		job            int64
	}
	var all []expired
	for rows.Next() {
		var e expired
		if err := rows.Scan(&e.lease, &e.job, &e.runtime); err != nil {
			rows.Close()
			return 0, err
		}
		all = append(all, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(all) == 0 {
		return 0, nil
	}
	// Shared lock against SetKillSwitch: an expiring lease cannot requeue a
	// job after SetKillSwitch has scanned queued jobs.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
		return 0, err
	}
	for _, e := range all {
		var team, state, cmd string
		var overdue bool
		// A passed deadline fails the job instead of requeueing it; kill and cancel still win.
		if err := tx.QueryRow(ctx, `WITH o AS (SELECT COALESCE(`+d.deadline("oj")+` <= clock_timestamp(), false) AS overdue FROM runtime_jobs oj WHERE oj.id = $1)
			UPDATE runtime_jobs j SET updated_at = now(), state = CASE
				WHEN command = 'kill' OR EXISTS (SELECT 1 FROM runtime_kill_switches k WHERE k.scope IN ('global', 'team:' || j.team)) THEN 'killed'
				WHEN command = 'cancel' THEN 'cancelled'
				WHEN NOT EXISTS (`+jobProfileLive+`) THEN 'cancelled'
				WHEN o.overdue THEN 'failed'
				WHEN on_expiry = 'requeue' AND attempts < max_attempts THEN 'queued'
				ELSE 'failed' END
			FROM o WHERE id = $1 RETURNING team, state, o.overdue AND command = 'continue' AND state = 'failed', command`, e.job).Scan(&team, &state, &overdue, &cmd); err != nil {
			return 0, err
		}
		var stamp error
		switch {
		case overdue:
			stamp = stampStop(ctx, tx, e.job, stampAlways, stopDeadline, "", false)
		case state == "killed" && cmd != cmdKill:
			// The shared kill-switch lock is held, so the switch that killed the job is still there.
			var reason *string
			if stamp = tx.QueryRow(ctx, `SELECT `+switchReason("t")+` FROM (SELECT $1::text AS team) t`, team).Scan(&reason); stamp == nil {
				stamp = stampStop(ctx, tx, e.job, keepKill, stopKillSwitch, deref(reason), true)
			}
		case state == "cancelled" && cmd != cmdCancel:
			stamp = stampStop(ctx, tx, e.job, keepAny, stopProfileNotLive, "", false)
		}
		if stamp != nil {
			return 0, stamp
		}
		detail := map[string]any{"lease_id": e.lease, "after": state}
		if overdue {
			detail["reason"] = reasonMaxRuntime
			if _, err := tx.Exec(ctx, `UPDATE runtime_jobs SET result = jsonb_build_object('code', $2::text) WHERE id = $1`, e.job, reasonMaxRuntime); err != nil {
				return 0, err
			}
		}
		if err := jobAudit(ctx, tx, caller{Kind: "Application", Ident: e.runtime}, "lease_expired", team, e.job, detail); err != nil {
			return 0, err
		}
	}
	return len(all), nil
}

// SweepLeases expires leases in one transaction. SKIP LOCKED lets several
// replicas sweep at once without handling a lease twice.
func (d *DB) SweepLeases(ctx context.Context) (int, error) {
	var n int
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		// Lock order (killSwitchLock): first, so settleAbandoned never holds a reservation while waiting for it.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
			return err
		}
		var err error
		if n, err = d.expireLeases(ctx, tx); err != nil {
			return err
		}
		if err = d.settleAbandoned(ctx, tx); err != nil {
			return err
		}
		return d.failOverdueQueued(ctx, tx)
	})
	return n, err
}

// failOverdueQueued fails requeued jobs whose deadline has passed: a retry
// never resets the deadline, so such a job can never be claimed again.
func (d *DB) failOverdueQueued(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `UPDATE runtime_jobs j SET state = 'failed', result = jsonb_build_object('code', $1::text), updated_at = now(), `+systemStop("j", stampAlways, stopDeadline, "''", false)+`
		WHERE id IN (SELECT q.id FROM runtime_jobs q WHERE q.state = 'queued' AND `+d.deadline("q")+` <= clock_timestamp() ORDER BY q.id FOR UPDATE SKIP LOCKED)
		RETURNING id, team`, reasonMaxRuntime)
	if err != nil {
		return err
	}
	type overdueJob struct {
		id   int64
		team string
	}
	jobs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (overdueJob, error) {
		var j overdueJob
		return j, row.Scan(&j.id, &j.team)
	})
	if err != nil {
		return err
	}
	for _, j := range jobs {
		// System, not Application: the security_incident detector reads every
		// Application row with a runtime action as a runtime's own (#3670).
		if err := jobAudit(ctx, tx, caller{Kind: "System", Ident: "fleet-control"}, "job_failed", j.team, j.id, map[string]any{"before": "queued", "after": "failed", "reason": reasonMaxRuntime}); err != nil {
			return err
		}
	}
	return nil
}

// sweepLoop runs SweepLeases every interval until ctx ends, so leases expire
// even when no runtime claims.
func sweepLoop(ctx context.Context, d *DB, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if n, err := d.SweepLeases(sctx); err != nil {
			slog.Error("lease sweep failed", "error", err)
		} else if n > 0 {
			slog.Info("lease sweep", "expired", n)
		}
		cancel()
		// Its own budget, so a slow lease sweep cannot starve the token deletion.
		tctx, tcancel := context.WithTimeout(ctx, 10*time.Second)
		if n, err := d.SweepOrdererTokens(tctx); err != nil {
			slog.Error("orderer token sweep failed", "error", err)
		} else if n > 0 {
			slog.Info("orderer token sweep", "deleted", n)
		}
		tcancel()
	}
}

// sweepIntervalFromEnv reads FLEET_RUNTIME_SWEEP_INTERVAL (1s to 5m, default 15s).
func sweepIntervalFromEnv() (time.Duration, error) {
	raw := os.Getenv("FLEET_RUNTIME_SWEEP_INTERVAL")
	if raw == "" {
		return 15 * time.Second, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < time.Second || d > 5*time.Minute {
		return 0, errors.New("FLEET_RUNTIME_SWEEP_INTERVAL must be a duration from 1s to 5m")
	}
	return d, nil
}

// jobProfileLive is true when the agent profile named in job j's spec is
// still published at the generation the job was bound to, approved,
// unrevoked, unexpired, and all of its grants and granted MCP servers
// remain live. A job without a profile or a bound generation (rows from
// before v1alpha1) is never live. An app's job also needs its workload
// binding (jobBindingLive).
const jobProfileLive = orderableProfileSQL + `r.namespace = j.submitted_spec->'agentProfile'->>'namespace' AND r.name = j.submitted_spec->'agentProfile'->>'name'
	AND g.generation = j.agent_profile_generation AND g.spec->>'principal' = j.principal AND ` + profileGrantsLiveSQL + ` AND ` + jobBindingLive

// jobBindingLive: a person's job from my-copilot has no binding. An app's
// job needs its binding unrevoked, still naming the job's profile, and the
// job's client id still a live workload in it. An app's job without a
// binding (ordered before #3756) is never live, and neither is a job ordered
// under a generation that was revoked later: a revocation is final for it.
// A job also dies once a published generation leaves its workload out, even
// if a later one adds it back (BindingNarrowed).
const jobBindingLive = `(CASE WHEN j.workload_binding_uid IS NULL THEN j.orderer_client_id = '' AND j.workload_client_id IS NULL
	ELSE EXISTS (SELECT 1 FROM workload_binding_resources br
		JOIN workload_binding_generations bg ON bg.namespace = br.namespace AND bg.name = br.name AND bg.generation = br.published_generation
		JOIN workload_binding_workloads bw ON bw.namespace = br.namespace AND bw.name = br.name AND bw.generation = br.published_generation
		WHERE br.uid = j.workload_binding_uid AND NOT br.revoked AND bg.revoked_at IS NULL AND bg.principal = j.principal
		  AND NOT EXISTS (SELECT 1 FROM agent_profile_resources spr WHERE spr.namespace = bg.namespace AND spr.name = bg.spec->'profileRef'->>'name'
		    AND spr.principal_changed_at IS NOT NULL AND (bg.approved_at IS NULL OR bg.approved_at <= spr.principal_changed_at)) AND bw.live AND bw.client_id = j.workload_client_id
		  AND br.namespace = j.submitted_spec->'agentProfile'->>'namespace' AND bg.spec->'profileRef'->>'name' = j.submitted_spec->'agentProfile'->>'name'
		  AND NOT EXISTS (SELECT 1 FROM workload_binding_generations rg WHERE rg.namespace = br.namespace AND rg.name = br.name
		    AND rg.revoked_at IS NOT NULL AND rg.generation >= j.workload_binding_generation)
		  AND NOT EXISTS (SELECT 1 FROM workload_binding_generations ng WHERE ng.namespace = br.namespace AND ng.name = br.name
		    AND ng.approved_at IS NOT NULL AND ng.generation > j.workload_binding_generation AND ng.generation <= br.published_generation
		    AND NOT EXISTS (SELECT 1 FROM workload_binding_workloads nw WHERE nw.namespace = ng.namespace AND nw.name = ng.name
		      AND nw.generation = ng.generation AND nw.client_id = j.workload_client_id))) END)`

// jobLive reports whether job id's profile is live (jobProfileLive).
func jobLive(ctx context.Context, tx pgx.Tx, id int64) (bool, error) {
	var live bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (`+jobProfileLive+`) FROM runtime_jobs j WHERE j.id = $1`, id).Scan(&live)
	return live, err
}

// errNoJob means nothing was claimable.
var errNoJob = errors.New("no job")

// Claim leases the oldest claimable job of the teams runtime's approved
// RuntimeBinding names (#3603); without one it is 403. A repeated token returns
// the lease it got first; concurrent claims never share a job (SKIP LOCKED).
// The job's deadline is set at its first claim (now + max runtime) and kept across retries; no lease outlives it.
func (d *DB) Claim(ctx context.Context, runtime, token string, ttl time.Duration) (*Lease, error) {
	if l, err := d.leaseByToken(ctx, runtime, token); err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return l, err
	}
	// Also swept here, so a claim sees freed jobs before the next tick. It
	// commits on its own: a claim that finds no job rolls back.
	if _, err := d.SweepLeases(ctx); err != nil {
		return nil, err
	}
	var leaseID string
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		var id int64
		var team string
		var attempt int
		// Serialise claims per token: otherwise a racing twin can skip-lock past
		// the oldest job and win with a younger one. The unique index stays the backstop.
		// Separate statements: READ COMMITTED snapshots per statement, so the
		// check must start after the lock is held to see the twin's lease.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1 || '/' || $2, 0))`, runtime, token); err != nil {
			return err
		}
		var leased bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runtime_leases WHERE runtime = $1 AND claim_token = $2)`, runtime, token).Scan(&leased); err != nil {
			return err
		}
		if leased {
			return nil
		}
		// Shared lock against SetKillSwitch: a switch being turned on is seen
		// before a queued job can be leased (#3150).
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
			return err
		}
		// Read in this transaction and share-locked, so an approval or revocation
		// (FOR UPDATE) is either seen whole or waits for the claim to commit.
		var teams []string
		err := tx.QueryRow(ctx, `SELECT teams FROM runtime_bindings WHERE client_id = $1 AND state = 'approved' FOR SHARE`, runtime).Scan(&teams)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoBinding
		}
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT id, team, attempts + 1 FROM runtime_jobs j
			WHERE state = 'queued' AND team = ANY($1)
			  AND NOT EXISTS (SELECT 1 FROM runtime_kill_switches k WHERE k.scope IN ('global', 'team:' || j.team))
			  AND COALESCE(`+d.deadline("j")+` > clock_timestamp(), true)
			  AND EXISTS (`+jobProfileLive+`)
			ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED`, teams).Scan(&id, &team, &attempt)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNoJob
		}
		if err != nil {
			return err
		}
		var deadline time.Time
		if err := tx.QueryRow(ctx, `UPDATE runtime_jobs j SET state = 'leased', attempts = $2, updated_at = now(),
				deadline_at = COALESCE(`+d.deadline("j")+`, clock_timestamp() + $3 * interval '1 millisecond') WHERE id = $1 RETURNING deadline_at`,
			id, attempt, d.maxRuntimeOrDefault().Milliseconds()).Scan(&deadline); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO runtime_leases (job_id, runtime, claim_token, expires_at) VALUES ($1, $2, $3, LEAST(clock_timestamp() + $4 * interval '1 millisecond', $5)) RETURNING id::text`,
			id, runtime, token, ttl.Milliseconds(), deadline).Scan(&leaseID); err != nil {
			return err
		}
		return jobAudit(ctx, tx, caller{Kind: "Application", Ident: runtime}, "job_claimed", team, id, map[string]any{"lease_id": leaseID, "attempt": attempt})
	})
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
		// The same token raced itself; the winner's lease is the answer.
		return d.leaseByToken(ctx, runtime, token)
	}
	if err != nil {
		return nil, err
	}
	return d.leaseByToken(ctx, runtime, token)
}

// ActiveLease answers one attempt only: an unknown team, no live lease and a stale attempt are the same
// errV1NotFound, so the caller cannot tell which jobs exist or how far a job has come.
func (d *DB) ActiveLease(ctx context.Context, team string, jobID int64, attempt int) (*ActiveLease, error) {
	var l ActiveLease
	var grants string
	// One statement: the expiry, the attempt, the profile and the binding are read together, so a heartbeat,
	// a reclaim or a profile or binding change cannot slip between reads.
	err := d.pool.QueryRow(ctx, `SELECT LEAST(l.expires_at, `+d.deadline("j")+`), `+strings.ReplaceAll(ttlSQL, "expires_at", "LEAST(l.expires_at, "+d.deadline("j")+")")+`, j.id, j.team, j.attempts, l.id::text, j.command, j.workload_client_id::text,
		j.principal, j.submitted_spec->'agentProfile'->>'namespace', j.submitted_spec->'agentProfile'->>'name', j.agent_profile_generation,
		(SELECT r.uid::text FROM agent_profile_resources r WHERE r.namespace = j.submitted_spec->'agentProfile'->>'namespace' AND r.name = j.submitted_spec->'agentProfile'->>'name'),
		(SELECT COALESCE(pg.spec->'grants', '[]') FROM agent_profile_generations pg WHERE pg.namespace = j.submitted_spec->'agentProfile'->>'namespace'
		   AND pg.name = j.submitted_spec->'agentProfile'->>'name' AND pg.generation = j.agent_profile_generation)::text
		`+d.activeLeaseFrom(), jobID, team, attempt).
		Scan(&l.LeaseExpiresAt, &l.LeaseTTLSeconds, &l.JobID, &l.Team, &l.Attempt, &l.LeaseID, &l.Command, &l.WorkloadClientID,
			&l.Principal, &l.Profile.Namespace, &l.Profile.Name, &l.Profile.Generation, &l.Profile.UID, &grants)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errV1NotFound
	}
	if err != nil {
		return nil, err
	}
	var spec []AgentGrantV1
	if err := json.Unmarshal([]byte(grants), &spec); err != nil {
		return nil, fmt.Errorf("profile grants of job %d: %w", jobID, err)
	}
	l.Grants = make([]LeaseGrant, 0, len(spec))
	for _, g := range spec {
		l.Grants = append(l.Grants, LeaseGrant{Route: g.ServerRef.key(), Tools: g.AllowedTools, MaxRisk: strings.ToLower(g.MaxRisk)})
	}
	return &l, nil
}

// activeLeaseFrom is the FROM and WHERE of a live lease for job $1 in team $2 at attempt $3, shared by the
// lease lookup and the orderer token fetch so both refuse the same leases.
func (d *DB) activeLeaseFrom() string {
	return `FROM runtime_leases l JOIN runtime_jobs j ON j.id = l.job_id
		WHERE EXISTS (` + jobProfileLive + `) AND j.id = $1 AND j.team = $2 AND j.attempts = $3
		  AND l.ended_at IS NULL AND l.expires_at > clock_timestamp()
		  AND COALESCE(` + d.deadline("j") + ` > clock_timestamp(), true)
		  AND j.state = 'leased' AND j.command <> 'kill'
		  AND NOT EXISTS (SELECT 1 FROM runtime_kill_switches k WHERE k.scope IN ('global', 'team:' || j.team))
		  AND ` + bindingServes + `
		  AND j.submitted_spec->'agentProfile'->>'namespace' = $2`
}

func (d *DB) leaseByToken(ctx context.Context, runtime, token string) (*Lease, error) {
	var l Lease
	var params string
	var ended *time.Time
	var expired, killed, live, served bool
	err := d.pool.QueryRow(ctx, `SELECT `+bindingServes+`, l.id::text, `+strings.ReplaceAll(ttlSQL, "expires_at", "LEAST(l.expires_at, "+d.deadline("j")+")")+`, LEAST(l.expires_at, `+d.deadline("j")+`), l.ended_at, l.expires_at <= clock_timestamp() OR COALESCE(`+d.deadline("j")+` <= clock_timestamp(), false),
		j.command = 'kill' OR EXISTS (SELECT 1 FROM runtime_kill_switches k WHERE k.scope IN ('global', 'team:' || j.team)),
		EXISTS (`+jobProfileLive+`), j.id, j.team, j.kind, j.params::text, j.attempts
		FROM runtime_leases l JOIN runtime_jobs j ON j.id = l.job_id WHERE l.runtime = $1 AND l.claim_token = $2`, runtime, token).
		Scan(&served, &l.LeaseID, &l.LeaseTTLSeconds, &l.LeaseExpiresAt, &ended, &expired, &killed, &live, &l.JobID, &l.Team, &l.Kind, &params, &l.Attempt)
	if err != nil {
		return nil, err
	}
	// A retried token gets nothing once the binding no longer serves the job's team.
	if !served {
		return nil, errNoBinding
	}
	// Expired, killed, under an active kill switch, or with a dead profile/grants counts as ended, as in heartbeat and finish.
	if ended != nil || expired || killed || !live {
		return nil, refuse(http.StatusGone, ReasonLeaseEnded, "lease has ended; claim with a new token")
	}
	l.Params = json.RawMessage(params)
	return &l, nil
}

// lockLease locks runtime's active lease and its job for the rest of tx.
func (d *DB) lockLease(ctx context.Context, tx pgx.Tx, runtime, leaseID string) (job int64, team, cmd string, err error) {
	var ended *time.Time
	var expired bool
	err = tx.QueryRow(ctx, `SELECT l.job_id, l.ended_at, j.team, j.command
		FROM runtime_leases l JOIN runtime_jobs j ON j.id = l.job_id
		WHERE l.id = $1::uuid AND l.runtime = $2 FOR UPDATE OF l, j`, leaseID, runtime).Scan(&job, &ended, &team, &cmd)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", "", refuse(http.StatusNotFound, ReasonNotFound, "lease not found")
	}
	// Under the binding lock, so a revocation or a narrower binding is either seen or waits for this commit.
	if err == nil {
		err = lockBinding(ctx, tx, runtime, team)
	}
	// Check expiry after the lock, on the wall clock: now() is fixed at
	// transaction start and would pass a lease that expired while waiting.
	if err == nil {
		// A passed job deadline ends the lease too, even before the lease row says so.
		err = tx.QueryRow(ctx, `SELECT l.expires_at <= clock_timestamp() OR COALESCE(`+d.deadline("j")+` <= clock_timestamp(), false)
			FROM runtime_leases l JOIN runtime_jobs j ON j.id = l.job_id WHERE l.id = $1::uuid`, leaseID).Scan(&expired)
	}
	if err == nil && (ended != nil || expired) {
		err = refuse(http.StatusGone, ReasonLeaseEnded, "lease is no longer held; stop the job")
	}
	return job, team, cmd, err
}

// Heartbeat extends a held lease and returns the job's command. A kill
// switch in scope turns it into kill. Kill ends the lease at once.
func (d *DB) Heartbeat(ctx context.Context, runtime, leaseID string, ttl time.Duration) (HeartbeatResponse, error) {
	var out HeartbeatResponse
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		job, team, cmd, err := d.lockLease(ctx, tx, runtime, leaseID)
		if err != nil {
			return err
		}
		// The reason is read with the check, so a switch released in between still names its reason.
		var swReason *string
		if err := tx.QueryRow(ctx, `SELECT `+switchReason("t")+` FROM (SELECT $1::text AS team) t`, team).Scan(&swReason); err != nil {
			return err
		}
		switched, swMsg := swReason != nil, deref(swReason)
		byCommand := cmd == cmdKill
		if switched {
			cmd = cmdKill
		}
		if cmd == cmdContinue {
			live, err := jobLive(ctx, tx, job)
			if err != nil {
				return err
			}
			if !live {
				// Same as a cancel through SetJobCommand: delivered below, the sweeper ends the job.
				cmd = cmdCancel
				if _, err := tx.Exec(ctx, `UPDATE runtime_jobs j SET command = 'cancel', updated_at = now(), `+systemStop("j", keepAny, stopProfileNotLive, "''", false)+` WHERE id = $1`, job); err != nil {
					return err
				}
				if err := jobAudit(ctx, tx, caller{Kind: "Application", Ident: runtime}, "job_cancel", team, job, map[string]any{"before": "leased", "after": "leased", "reason": "agent profile is no longer live"}); err != nil {
					return err
				}
			}
		}
		out.Command = cmd
		if cmd == cmdKill {
			if err := tx.QueryRow(ctx, `UPDATE runtime_leases SET ended_at = now() WHERE id = $1::uuid RETURNING ended_at`, leaseID).Scan(&out.LeaseExpiresAt); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE runtime_jobs SET state = 'killed', command = 'kill', updated_at = now() WHERE id = $1`, job); err != nil {
				return err
			}
			if switched && !byCommand {
				if err := stampStop(ctx, tx, job, keepKill, stopKillSwitch, swMsg, true); err != nil {
					return err
				}
			}
			return jobAudit(ctx, tx, caller{Kind: "Application", Ident: runtime}, "kill_delivered", team, job, map[string]any{"lease_id": leaseID, "kill_switch": switched})
		}
		// shortcut: a plain extension is not audited (one row per heartbeat
		// per job); claim, commands and lease end are.
		// After cancel is delivered the lease is capped at one TTL from the
		// first delivery; the sweeper then marks the job cancelled.
		var first bool
		if err := tx.QueryRow(ctx, `UPDATE runtime_leases SET
				cancel_delivered_at = CASE WHEN $3 THEN COALESCE(cancel_delivered_at, now()) END,
				expires_at = LEAST(CASE WHEN $3 THEN LEAST(clock_timestamp(), COALESCE(cancel_delivered_at, now())) ELSE clock_timestamp() END + $2 * interval '1 millisecond',
					(SELECT `+d.deadline("hj")+` FROM runtime_jobs hj WHERE hj.id = runtime_leases.job_id))
			WHERE id = $1::uuid
			RETURNING expires_at, `+ttlSQL+`, $3 AND cancel_delivered_at = now()`, leaseID, ttl.Milliseconds(), cmd == cmdCancel).
			Scan(&out.LeaseExpiresAt, &out.LeaseTTLSeconds, &first); err != nil {
			return err
		}
		if first {
			return jobAudit(ctx, tx, caller{Kind: "Application", Ident: runtime}, "cancel_delivered", team, job, map[string]any{"lease_id": leaseID})
		}
		return nil
	})
	return out, err
}

// Finish ends a held lease with a result. A pending kill (job command or
// kill switch) or cancel wins over the reported result; the result is kept
// in result and the audit row.
func (d *DB) Finish(ctx context.Context, runtime, leaseID string, ok bool, code, message string) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		job, team, cmd, err := d.lockLease(ctx, tx, runtime, leaseID)
		if err != nil {
			return err
		}
		// The reason is read with the check, so a switch released in between still names its reason.
		var swReason *string
		if err := tx.QueryRow(ctx, `SELECT `+switchReason("t")+` FROM (SELECT $1::text AS team) t`, team).Scan(&swReason); err != nil {
			return err
		}
		switched, swMsg := swReason != nil, deref(swReason)
		live, liveErr := jobLive(ctx, tx, job)
		if liveErr != nil {
			return liveErr
		}
		state := "failed"
		switch {
		case cmd == cmdKill || switched:
			state = "killed"
		// A sandbox rejection stays failed, never cancelled, so the security signal survives.
		case code == codeSandboxRejected:
		case cmd == cmdCancel || !live:
			state = "cancelled"
		case ok:
			state = "succeeded"
		}
		result, _ := json.Marshal(map[string]string{"code": code, "message": message})
		if _, err := tx.Exec(ctx, `UPDATE runtime_leases SET ended_at = now() WHERE id = $1::uuid`, leaseID); err != nil {
			return err
		}
		// Rechecked here: the deadline may pass between lockLease and this write; 410 rolls the finish back.
		tag, uerr := tx.Exec(ctx, `UPDATE runtime_jobs j SET state = $2, result = $3::jsonb, updated_at = now()
			WHERE id = $1 AND NOT COALESCE(`+d.deadline("j")+` <= clock_timestamp(), false)`, job, state, string(result))
		if uerr != nil {
			return uerr
		}
		if tag.RowsAffected() == 0 {
			return refuse(http.StatusGone, ReasonLeaseEnded, "lease is no longer held; stop the job")
		}
		var stamp error
		switch {
		case state == "killed" && cmd != cmdKill:
			stamp = stampStop(ctx, tx, job, keepKill, stopKillSwitch, swMsg, true)
		case state == "failed" && code == codeSandboxRejected:
			stamp = stampStop(ctx, tx, job, stampAlways, stopSandboxRejected, "", false)
		case state == "cancelled" && cmd != cmdCancel:
			stamp = stampStop(ctx, tx, job, keepAny, stopProfileNotLive, "", false)
		}
		if stamp != nil {
			return stamp
		}
		return jobAudit(ctx, tx, caller{Kind: "Application", Ident: runtime}, "job_"+state, team, job, map[string]any{"lease_id": leaseID, "code": code, "reported_ok": ok})
	})
}

// runtimeAuth lets only fleet-runtime's Entra app tokens through: idtyp=app
// and an azp on the exact allowlist.
type runtimeAuth struct {
	a     *auth.Authz
	allow map[string][]string // the manifest: client id to the teams that seed its RuntimeBinding
	ttl   time.Duration
	// maxRuntime is each job's deadline, counted from its first claim.
	maxRuntime time.Duration
	wait       time.Duration
}

// runtimeAuthFromEnv reads FLEET_RUNTIME_CLIENT_IDS (comma-separated
// <Entra client id>=<team>[|<team>...]) and FLEET_RUNTIME_LEASE_TTL. An unset allowlist returns nil:
// the /runtime routes are not mounted.
func runtimeAuthFromEnv(a *auth.Authz) (*runtimeAuth, error) {
	ra, err := newRuntimeAuth(a, os.Getenv("FLEET_RUNTIME_CLIENT_IDS"), os.Getenv("FLEET_RUNTIME_LEASE_TTL"))
	if ra == nil || err != nil {
		return ra, err
	}
	if raw := os.Getenv("FLEET_RUNTIME_MAX_JOB_RUNTIME"); raw != "" {
		if ra.maxRuntime, err = time.ParseDuration(raw); err != nil || ra.maxRuntime < time.Minute || ra.maxRuntime > 24*time.Hour {
			return nil, errors.New("FLEET_RUNTIME_MAX_JOB_RUNTIME must be a duration from 1m to 24h")
		}
	}
	return ra, nil
}

func newRuntimeAuth(a *auth.Authz, ids, ttlRaw string) (*runtimeAuth, error) {
	allow := map[string][]string{}
	for entry := range strings.SplitSeq(ids, ",") {
		if entry = strings.TrimSpace(entry); entry == "" {
			continue
		}
		// A runtime claims only the jobs of the teams it serves (#2854).
		id, teamList, _ := strings.Cut(entry, "=")
		if id = strings.TrimSpace(id); id == "" {
			return nil, errors.New("FLEET_RUNTIME_CLIENT_IDS: an entry has no client id")
		}
		var teams []string
		for team := range strings.SplitSeq(teamList, "|") {
			if !dnsLabelRegex.MatchString(team) {
				return nil, fmt.Errorf("FLEET_RUNTIME_CLIENT_IDS: %s needs =<team>[|<team>...] with valid team names", id)
			}
			teams = append(teams, team)
		}
		if a.KnownClient(id) {
			return nil, fmt.Errorf("FLEET_RUNTIME_CLIENT_IDS: %s is already another caller", id)
		}
		allow[id] = teams
	}
	if len(allow) == 0 {
		return nil, nil
	}
	ttl := defaultLeaseTTL
	if ttlRaw != "" {
		var err error
		if ttl, err = time.ParseDuration(ttlRaw); err != nil || ttl < 10*time.Second || ttl > 10*time.Minute {
			return nil, errors.New("FLEET_RUNTIME_LEASE_TTL must be a duration from 10s to 10m")
		}
	}
	return &runtimeAuth{a: a, allow: allow, ttl: ttl, maxRuntime: defaultMaxRuntime, wait: claimWait}, nil
}

type runtimeHandler func(w http.ResponseWriter, r *http.Request, js jobStore, runtime string) error

// runtimeRoute needs a runtime worker admitted by routeTable (403 otherwise)
// and the database (503).
func (s *server) runtimeRoute(h runtimeHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := callerOf(r.Context())
		if c == nil || c.typ != callerRuntimeWorker {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		js := s.jobs()
		if js == nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		// The manifest admitted the client; it also needs an approved binding (#3603). Claim rechecks in its transaction.
		if db, ok := js.(*DB); ok {
			ctx, cancel := dbCtx(r)
			bound, err := db.RuntimeBound(ctx, c.azp)
			cancel()
			if err != nil {
				writeAPIError(w, "runtime", err)
				return
			}
			if !bound {
				http.Error(w, "no approved RuntimeBinding for this client", http.StatusForbidden)
				return
			}
		}
		writeAPIError(w, "runtime", h(w, r, js, c.azp))
	}
}

func (s *server) jobs() jobStore {
	if box := s.store.Load(); box != nil {
		js, _ := box.snapshotStore.(jobStore)
		return js
	}
	return nil
}

// teamRe is a Kubernetes namespace name (DNS-1123 label).
var teamRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// leaseQuery reads team, job_id and attempt, answering 400 for a bad one.
func leaseQuery(w http.ResponseWriter, r *http.Request) (team string, jobID int64, attempt int, ok bool) {
	q := r.URL.Query()
	jobID, err := strconv.ParseInt(q.Get("job_id"), 10, 64)
	if err != nil || jobID <= 0 || strconv.FormatInt(jobID, 10) != q.Get("job_id") {
		http.Error(w, "job_id must be a positive integer", http.StatusBadRequest)
		return "", 0, 0, false
	}
	// 32 bits: runtime_jobs.attempts is a Postgres INT, so a larger value must be a 400, not a database error.
	attempt64, err := strconv.ParseInt(q.Get("attempt"), 10, 32)
	attempt = int(attempt64)
	if err != nil || attempt <= 0 || strconv.Itoa(attempt) != q.Get("attempt") {
		http.Error(w, "attempt must be a positive integer", http.StatusBadRequest)
		return "", 0, 0, false
	}
	team = q.Get("team")
	if !teamRe.MatchString(team) {
		http.Error(w, "team must be a namespace name", http.StatusBadRequest)
		return "", 0, 0, false
	}
	return team, jobID, attempt, true
}

func (s *server) activeLease(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	team, jobID, attempt, ok := leaseQuery(w, r)
	if !ok {
		return
	}
	js := s.jobs()
	if js == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := dbCtx(r)
	defer cancel()
	l, err := js.ActiveLease(ctx, team, jobID, attempt)
	if err != nil {
		writeAPIError(w, "active lease lookup", err)
		return
	}
	writeJSON(w, l)
}

func dbCtx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 5*time.Second)
}

func (ra *runtimeAuth) claim(w http.ResponseWriter, r *http.Request, js jobStore, runtime string) error {
	var req ClaimRequest
	if err := decodeBody(w, r, &req); err != nil {
		return err
	}
	if !claimTokenRegex.MatchString(req.ClaimToken) {
		return refuse(http.StatusBadRequest, ReasonBadRequest, "claim_token must be 16 to 128 characters of [A-Za-z0-9._-]")
	}
	deadline := time.Now().Add(ra.wait)
	for {
		ctx, cancel := dbCtx(r)
		l, err := js.Claim(ctx, runtime, req.ClaimToken, ra.ttl)
		cancel()
		if err == nil {
			writeJSON(w, l)
			return nil
		}
		if !errors.Is(err, errNoJob) {
			return err
		}
		// shortcut: polls every second; LISTEN/NOTIFY if claim load matters.
		if time.Until(deadline) < time.Second {
			w.WriteHeader(http.StatusNoContent)
			return nil
		}
		select {
		case <-r.Context().Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}

func validLease(id string) error {
	if !uuidRegex.MatchString(id) {
		return refuse(http.StatusBadRequest, ReasonBadRequest, "lease_id must be a lowercase UUID")
	}
	return nil
}

func (ra *runtimeAuth) heartbeat(w http.ResponseWriter, r *http.Request, js jobStore, runtime string) error {
	var req HeartbeatRequest
	if err := decodeBody(w, r, &req); err != nil {
		return err
	}
	if err := validLease(req.LeaseID); err != nil {
		return err
	}
	ctx, cancel := dbCtx(r)
	defer cancel()
	out, err := js.Heartbeat(ctx, runtime, req.LeaseID, ra.ttl)
	if err == nil {
		writeJSON(w, out)
	}
	return err
}

func finish(ok bool) runtimeHandler {
	return func(w http.ResponseWriter, r *http.Request, js jobStore, runtime string) error {
		var req FinishRequest
		if err := decodeBody(w, r, &req); err != nil {
			return err
		}
		if err := validLease(req.LeaseID); err != nil {
			return err
		}
		if !codeRegex.MatchString(req.Code) || len(req.Message) > 500 {
			return refuse(http.StatusBadRequest, ReasonBadRequest, "code must match [a-z0-9_]{1,64} and message be at most 500 characters")
		}
		if ok && req.Code == codeSandboxRejected {
			return refuse(http.StatusBadRequest, ReasonBadRequest, "sandbox_rejected is a failure; send it to /runtime/v1/fail")
		}
		ctx, cancel := dbCtx(r)
		defer cancel()
		if err := js.Finish(ctx, runtime, req.LeaseID, ok, req.Code, req.Message); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

// writeAuthError answers a failed token check and reports whether err was nil.
func writeAuthError(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, auth.ErrUnauthorized):
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	default:
		slog.Error("token introspection failed", "error", err)
		http.Error(w, "token validation unavailable", http.StatusServiceUnavailable)
	}
	return false
}

// writeAPIError answers an apiError with its code and anything else with 503.
func writeAPIError(w http.ResponseWriter, what string, err error) {
	if err == nil {
		return
	}
	if apiErr, ok := errors.AsType[*apiError](err); ok {
		http.Error(w, apiErr.msg, apiErr.code)
		return
	}
	if status, ok := errors.AsType[*statusError](err); ok {
		http.Error(w, status.msg, status.code)
		return
	}
	slog.Error(what+" failed", "error", err)
	http.Error(w, "database unavailable", http.StatusServiceUnavailable)
}
