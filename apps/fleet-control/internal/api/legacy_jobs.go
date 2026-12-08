//lint:file-ignore U1000 shortcut: interim during #3812 lanes (b)-(d) and PR2, which use or delete these.
package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/store"
)

// Leftovers of AgentJob that budget.go, orderertoken.go and apis_jobs.go still compile against.
// shortcut: removed by lanes (b), (c) and (d) of #3812; nothing here runs against the new schema.

const (
	// defaultMaxRuntime is FLEET_RUNTIME_MAX_JOB_RUNTIME when unset. The
	// design names no value; the migration backfills with the same hour.
	defaultMaxRuntime = time.Hour
	// reasonMaxRuntime is the result code of a job ended by its deadline.
	reasonMaxRuntime = "max_runtime_exceeded"
	// codeSandboxRejected on /runtime/v1/fail means the sandbox refused or stopped the actor (#3566).
	codeSandboxRejected = "sandbox_rejected"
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

// Clocks: the runtime must not compare lease_expires_at with its own clock.
// Its local deadline is the monotonic time it SENT the request plus
// lease_ttl_seconds, so time spent in transit only shortens the lease. Any
// heartbeat answer other than 200, a timeout, a network error, or an answer
// that arrives after the local deadline is not an ack: the deadline stays,
// and the job stops when it passes. Each heartbeat request is bounded by the
// time left.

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

// deadline is job alias j's effective deadline: the stored one, or for a job
// claimed by an older replica during rollout, its first lease plus the max
// runtime. Every deadline check uses this, so a missing value never means
// "no limit" or a fresh budget. A job never leased has none.
func (d *DB) deadline(j string) string {
	// A job never claimed has no leases: skip the lease scan (claim sweeps every queued job).
	return fmt.Sprintf(`CASE WHEN %[1]s.attempts = 0 THEN %[1]s.deadline_at ELSE COALESCE(%[1]s.deadline_at, (SELECT min(fl.created_at) FROM runtime_leases fl WHERE fl.job_id = %[1]s.id) + interval '%[2]d milliseconds') END`, j, d.maxRuntimeOrDefault().Milliseconds())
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

// validLegacyLease is the old lease check budget.go still calls.
// shortcut: lane (c) replaces it with validLease(run, lease).
func validLegacyLease(id string) error {
	if !uuidRegex.MatchString(id) {
		return refuse(http.StatusBadRequest, ReasonBadRequest, "lease_id must be a lowercase UUID")
	}
	return nil
}
