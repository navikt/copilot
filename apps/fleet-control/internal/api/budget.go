//lint:file-ignore U1000 shortcut: interim during #3812 lanes (b)-(d) and PR2, which use or delete these.
package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// JobBudgetCapMicroUSD is the spend cap per job across all attempts: a tenth of the default team cap of
// 50 USD per month in vertexproxy, so one job cannot spend a team's month (night review B1, S2).
// shortcut: same cap for every job; teams cannot raise it, the operator group changes it here. Make it configurable only if the owner decides so.
const JobBudgetCapMicroUSD int64 = 5_000_000

// AutonomousAppDailyCapMicroUSD caps what one «På vegne av team» app spends over the last 24 hours, across
// all its jobs (F155). Team copilot changes it here, like JobBudgetCapMicroUSD.
const AutonomousAppDailyCapMicroUSD int64 = 25_000_000

// budgetSweepGrace leaves the proxy time to settle a call itself after its lease ends: it cuts open calls at
// the lease end, so a reservation still open this long after is from a proxy that died.
const budgetSweepGrace = 5 * time.Minute

// Ledger errors. Exceeded kills the job; conflict means a reservation ID came back with other values.
var (
	ErrJobBudgetExceeded   = errors.New("job budget exceeded")
	ErrReservationConflict = errors.New("reservation ID reused with other values")
)

// Budget operations.
const (
	BudgetReserve = "reserve"
	BudgetSettle  = "settle"  // charged becomes the actual cost, overrun included
	BudgetRelease = "release" // refused before any charge could exist: charged becomes 0
)

var budgetSystem = caller{Kind: "System", Ident: "fleet-control"}

func jobSpend(ctx context.Context, tx pgx.Tx, jobID int64) (used int64, err error) {
	err = tx.QueryRow(ctx, `SELECT COALESCE(SUM(charged), 0) FROM runtime_budget_reservations WHERE job_id = $1`, jobID).Scan(&used)
	return used, err
}

// killOverBudget stops the job as SetJobCommand does: a queued job (requeued after its lease expired) is
// killed at once, a leased one gets kill on its next heartbeat. Audited only when a row changed. The
// caller holds the job row lock.
func killOverBudget(ctx context.Context, tx pgx.Tx, jobID int64, team string, detail map[string]any) error {
	var before, after string
	err := tx.QueryRow(ctx, `UPDATE runtime_jobs j SET command = 'kill', updated_at = now(), `+systemStop("j", keepKill, stopBudgetExceeded, "''", true)+`,
			state = CASE j.state WHEN 'queued' THEN 'killed' ELSE j.state END
		FROM runtime_jobs o WHERE o.id = j.id AND j.id = $1 AND j.state IN ('queued', 'leased') AND j.command <> 'kill'
		RETURNING o.state, j.state`, jobID).Scan(&before, &after)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	detail["reason"], detail["before"], detail["after"] = "job budget exceeded", before, after
	return jobAudit(ctx, tx, budgetSystem, "job_kill", team, jobID, detail)
}

// Reserve holds amount against the job's cap for one model call. The job row is locked, so concurrent
// reservations are serialised and cannot pass the cap together. A refusal over the cap, a single hold above
// the cap included, kills the job. An unknown job, an ended lease, another job's lease and another job's
// reservation ID all get the same 404. Retrying an open reservation with the same values on the same live
// lease returns the job's spend without a second charge. A lease ActiveLease would refuse (profile, RuntimeBinding, WorkloadBinding, principal) is an ended lease.
func (d *DB) Reserve(ctx context.Context, jobID int64, leaseID, reservationID string, amount int64) (used int64, err error) {
	if amount <= 0 || amount > 1<<40 || validLegacyLease(leaseID) != nil || validLegacyLease(reservationID) != nil {
		return 0, refuse(http.StatusBadRequest, ReasonInvalid, "invalid reservation")
	}
	over := false
	err = pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		var team string
		// Lock order (killSwitchLock): kill switch, job, reservation. Lock first, then check the lease on the
		// wall clock: a lease that expired while waiting is refused.
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
			return err
		}
		var principal string
		var app *string
		err = tx.QueryRow(ctx, `SELECT j.team, j.principal, j.workload_client_id::text FROM runtime_jobs j WHERE j.id = $1 FOR UPDATE`, jobID).Scan(&team, &principal, &app)
		if errors.Is(err, pgx.ErrNoRows) {
			return errV1NotFound
		}
		if err != nil {
			return err
		}
		// Serialises the app's reservations across its jobs, whose row locks do not block each other; before the
		// lease check, so a lease that expires while waiting is refused.
		if principal != PrincipalDelegated && app != nil {
			if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('fleet-app-budget:' || $1, 0))`, *app); err != nil {
				return err
			}
		}
		// Share-locked like Claim and before the wall-clock checks, so a RuntimeBinding revocation (FOR UPDATE) waits for this reservation or is seen.
		var served int
		err = tx.QueryRow(ctx, `SELECT 1 FROM runtime_bindings b JOIN runtime_leases l ON b.client_id = l.runtime JOIN runtime_jobs j ON j.id = l.job_id
			WHERE l.id = $2::uuid AND j.id = $1 AND b.state = 'approved' AND j.team = ANY(b.teams) FOR SHARE OF b`, jobID, leaseID).Scan(&served)
		if errors.Is(err, pgx.ErrNoRows) {
			return errV1NotFound
		}
		if err != nil {
			return err
		}
		var live bool
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runtime_leases l JOIN runtime_jobs j ON j.id = l.job_id
			WHERE l.id = $2::uuid AND l.job_id = $1 AND l.ended_at IS NULL AND l.expires_at > clock_timestamp()
			  AND COALESCE(`+d.deadline("j")+` > clock_timestamp(), true)
			  AND j.state = 'leased' AND j.command = 'continue'
			  AND NOT EXISTS (SELECT 1 FROM runtime_kill_switches k WHERE k.scope IN ('global', 'team:' || j.team))
			  AND EXISTS (`+strings.Replace(jobProfileLive, "g.expires_at > now()", "g.expires_at > clock_timestamp()", 1)+`))`, jobID, leaseID).Scan(&live)
		if err != nil {
			return err
		}
		if !live {
			return errV1NotFound
		}
		var oldJob, oldAmount int64
		var oldLease string
		var open bool
		err = tx.QueryRow(ctx, `SELECT job_id, lease_id::text, reserved, outcome IS NULL FROM runtime_budget_reservations WHERE reservation_id = $1::uuid`, reservationID).
			Scan(&oldJob, &oldLease, &oldAmount, &open)
		switch {
		case err == nil && (oldJob != jobID || !open):
			return errV1NotFound
		case err == nil && (oldLease != leaseID || oldAmount != amount):
			return ErrReservationConflict
		case err == nil:
			used, err = jobSpend(ctx, tx, jobID)
			return err
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		if used, err = jobSpend(ctx, tx, jobID); err != nil {
			return err
		}
		if used > JobBudgetCapMicroUSD-amount { // no overflow: amount <= 1<<40
			over = true
			return killOverBudget(ctx, tx, jobID, team, map[string]any{"used_micro_usd": used, "requested_micro_usd": amount})
		}
		if principal != PrincipalDelegated {
			// Anything but Delegated is an app's job: no app on the row is over the cap at once.
			appUsed := AutonomousAppDailyCapMicroUSD
			if app != nil {
				if err = tx.QueryRow(ctx, `SELECT COALESCE(SUM(b.charged), 0) FROM runtime_budget_reservations b JOIN runtime_jobs j ON j.id = b.job_id
					WHERE j.workload_client_id = $1::uuid AND j.principal <> 'Delegated' AND b.created_at > now() - interval '24 hours'`, *app).Scan(&appUsed); err != nil {
					return err
				}
			}
			if appUsed > AutonomousAppDailyCapMicroUSD-amount {
				over = true
				return killOverBudget(ctx, tx, jobID, team, map[string]any{"app_used_micro_usd": appUsed, "requested_micro_usd": amount, "cap": "app_daily"})
			}
		}
		// Another job may insert the same ID at once (its own row lock does not block this one).
		tag, insErr := tx.Exec(ctx, `INSERT INTO runtime_budget_reservations (reservation_id, job_id, lease_id, reserved, charged)
			VALUES ($1::uuid, $2, $3::uuid, $4, $4) ON CONFLICT (reservation_id) DO NOTHING`, reservationID, jobID, leaseID, amount)
		if insErr != nil {
			return insErr
		}
		if tag.RowsAffected() == 0 {
			return errV1NotFound
		}
		used += amount
		return nil
	})
	if err == nil && over {
		err = ErrJobBudgetExceeded
	}
	return used, err
}

// CloseReservation settles or releases one call of jobID once. It works after the lease has ended: the
// spend has already happened. A settle above the hold is recorded in full, and if it puts the job past
// the cap the job is killed, but the settle still succeeds. Repeating the same close is a no-op; any other
// second close is ErrReservationConflict, so a settle never counts twice.
func (d *DB) CloseReservation(ctx context.Context, jobID int64, reservationID, op string, actual int64) (used int64, err error) {
	if validLegacyLease(reservationID) != nil || actual < 0 || actual > 1<<40 || (op != BudgetSettle && op != BudgetRelease) || (op == BudgetRelease && actual != 0) {
		return 0, refuse(http.StatusBadRequest, ReasonInvalid, "invalid close")
	}
	outcome := map[string]string{BudgetSettle: "settled", BudgetRelease: "released"}[op]
	err = pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		var team string
		// Lock order (killSwitchLock): kill switch, job, reservation.
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT team FROM runtime_jobs WHERE id = $1 FOR UPDATE`, jobID).Scan(&team)
		if errors.Is(err, pgx.ErrNoRows) {
			return errV1NotFound
		}
		if err != nil {
			return err
		}
		var prev *string
		var charged int64
		var swept bool
		err = tx.QueryRow(ctx, `SELECT outcome, charged, swept FROM runtime_budget_reservations WHERE reservation_id = $1::uuid AND job_id = $2 FOR UPDATE`,
			reservationID, jobID).Scan(&prev, &charged, &swept)
		if errors.Is(err, pgx.ErrNoRows) {
			return errV1NotFound
		}
		if err != nil {
			return err
		}
		// A swept row holds the sweeper's estimate; the proxy's own close replaces it once.
		if prev != nil && !swept {
			if *prev != outcome || (op == BudgetSettle && charged != actual) {
				return ErrReservationConflict
			}
			used, err = jobSpend(ctx, tx, jobID)
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE runtime_budget_reservations SET outcome = $3,
			charged = CASE $3 WHEN 'settled' THEN $2::bigint ELSE 0 END, swept = false, closed_at = now()
			WHERE reservation_id = $1::uuid`, reservationID, actual, outcome); err != nil {
			return err
		}
		if used, err = jobSpend(ctx, tx, jobID); err != nil {
			return err
		}
		if used > JobBudgetCapMicroUSD {
			return killOverBudget(ctx, tx, jobID, team, map[string]any{"used_micro_usd": used, "reservation_id": reservationID})
		}
		return nil
	})
	return used, err
}

// settleAbandoned settles, at the full hold, reservations still open budgetSweepGrace after their lease
// ended, with one audit row each: the proxy that held them is gone and Google may have billed.
func (d *DB) settleAbandoned(ctx context.Context, tx pgx.Tx) error {
	// Lock order (killSwitchLock): the caller holds the kill-switch lock; jobs here, then their reservations.
	// SKIP LOCKED at both levels: a job or reservation busy elsewhere waits for the next sweep.
	rows, err := tx.Query(ctx, `WITH jobs AS (
			SELECT j.id FROM runtime_jobs j WHERE j.id IN (SELECT s.job_id FROM runtime_budget_reservations s
				JOIN runtime_leases l ON l.id = s.lease_id
				WHERE s.outcome IS NULL AND COALESCE(l.ended_at, l.expires_at) < clock_timestamp() - make_interval(secs => $1))
			ORDER BY j.id FOR UPDATE OF j SKIP LOCKED)
		UPDATE runtime_budget_reservations r SET outcome = 'settled', charged = r.reserved, swept = true, closed_at = now()
		FROM runtime_jobs j
		WHERE j.id = r.job_id AND r.reservation_id IN (SELECT s.reservation_id FROM runtime_budget_reservations s
			JOIN runtime_leases l ON l.id = s.lease_id
			WHERE s.job_id IN (SELECT id FROM jobs) AND s.outcome IS NULL
			  AND COALESCE(l.ended_at, l.expires_at) < clock_timestamp() - make_interval(secs => $1)
			ORDER BY s.reservation_id FOR UPDATE OF s SKIP LOCKED)
		RETURNING r.reservation_id::text, r.job_id, j.team, r.reserved`, budgetSweepGrace.Seconds())
	if err != nil {
		return err
	}
	type row struct {
		id       string
		job      int64
		team     string
		reserved int64
	}
	var done []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.job, &r.team, &r.reserved); err != nil {
			rows.Close()
			return err
		}
		done = append(done, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range done {
		if err := jobAudit(ctx, tx, budgetSystem, "budget_settled_at_lease_end", r.team, r.job,
			map[string]any{"reservation_id": r.id, "charged_micro_usd": r.reserved}); err != nil {
			return err
		}
	}
	return nil
}

// JobBudgetUsed is the job's spend over every attempt: open holds plus settled costs.
func (d *DB) JobBudgetUsed(ctx context.Context, jobID int64) (int64, error) {
	var used int64
	err := d.pool.QueryRow(ctx, `SELECT COALESCE(SUM(charged), 0) FROM runtime_budget_reservations WHERE job_id = $1`, jobID).Scan(&used)
	return used, err
}

type budgetStore interface {
	Reserve(ctx context.Context, jobID int64, leaseID, reservationID string, amount int64) (int64, error)
	CloseReservation(ctx context.Context, jobID int64, reservationID, op string, actual int64) (int64, error)
}

// BudgetRequest is the body of POST /internal/v1/runtime/leases/{jobId}/budget. lease_id is needed on
// reserve only; amount is the hold on reserve, the actual cost on settle and 0 on release.
type BudgetRequest struct {
	Op            string `json:"op"`
	LeaseID       string `json:"lease_id"`
	ReservationID string `json:"reservation_id"`
	Amount        int64  `json:"amount_micro_usd"`
}

// BudgetResponse is the job's spend after the operation.
type BudgetResponse struct {
	Used int64 `json:"used_micro_usd"`
	Cap  int64 `json:"cap_micro_usd"`
}

// budget serves the Vertex proxy (route table: fleet-gateway-runtime only). Over the cap is 403
// budget_exceeded; an unknown job, an ended lease or another job's lease is the same 404.
func (s *server) budget(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	jobID, err := strconv.ParseInt(r.PathValue("jobId"), 10, 64)
	if err != nil || jobID <= 0 || strconv.FormatInt(jobID, 10) != r.PathValue("jobId") {
		writeAPIError(w, "budget", errV1NotFound)
		return
	}
	bs, _ := s.runs().(budgetStore)
	if bs == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	var req BudgetRequest
	if err = decodeBody(w, r, &req); err != nil {
		writeAPIError(w, "budget", err)
		return
	}
	ctx, cancel := dbCtx(r)
	defer cancel()
	var used int64
	if req.Op == BudgetReserve {
		used, err = bs.Reserve(ctx, jobID, req.LeaseID, req.ReservationID, req.Amount)
	} else {
		used, err = bs.CloseReservation(ctx, jobID, req.ReservationID, req.Op, req.Amount)
	}
	switch {
	case errors.Is(err, ErrJobBudgetExceeded):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":"budget_exceeded"}`)
	case errors.Is(err, ErrReservationConflict):
		http.Error(w, "reservation ID reused with other values", http.StatusConflict)
	case err != nil:
		writeAPIError(w, "budget", err)
	default:
		writeJSON(w, BudgetResponse{Used: used, Cap: JobBudgetCapMicroUSD})
	}
}
