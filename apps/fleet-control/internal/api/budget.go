package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
)

// JobBudgetCapMicroUSD is the spend cap per job across all attempts: a tenth of the default team cap of
// 50 USD per month in vertexproxy, so one job cannot spend a team's month (night review B1, S2).
const JobBudgetCapMicroUSD int64 = 5_000_000

// Ledger errors. Exceeded kills the job; conflict means a reservation ID came back with other values.
var (
	ErrJobBudgetExceeded   = errors.New("job budget exceeded")
	ErrReservationConflict = errors.New("reservation ID reused with other values")
	ErrUnknownReservation  = errors.New("unknown reservation")
)

// Budget outcomes for CloseReservation.
const (
	BudgetSettled  = "settled"  // charged becomes the actual cost, overrun included
	BudgetReleased = "released" // refused before any charge could exist: charged becomes 0
	BudgetKept     = "kept"     // ambiguous outcome: the whole hold stays charged
)

// Reserve holds amount against the job's cap for one model call. The job row is locked, so concurrent
// reservations are serialised and cannot pass the cap together. A refusal over the cap kills the job.
// Retrying with the same reservation ID and values returns the job's spend without a second charge.
func (d *DB) Reserve(ctx context.Context, jobID int64, leaseID, reservationID string, amount int64) (used int64, err error) {
	if amount <= 0 || amount > JobBudgetCapMicroUSD || validLease(leaseID) != nil || validLease(reservationID) != nil {
		return 0, refuse(http.StatusBadRequest, ReasonInvalid, "invalid reservation")
	}
	over := false
	err = pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		var team string
		// Lock first, then check the lease on the wall clock: a lease that expired while waiting is refused.
		err = tx.QueryRow(ctx, `SELECT j.team FROM runtime_jobs j WHERE j.id = $1 FOR UPDATE`, jobID).Scan(&team)
		if errors.Is(err, pgx.ErrNoRows) {
			return refuse(http.StatusNotFound, ReasonNotFound, "job not found")
		}
		if err != nil {
			return err
		}
		var oldJob int64
		var oldLease string
		var oldAmount int64
		err = tx.QueryRow(ctx, `SELECT job_id, lease_id::text, reserved FROM runtime_budget_reservations WHERE reservation_id = $1::uuid`, reservationID).
			Scan(&oldJob, &oldLease, &oldAmount)
		if err == nil {
			if oldJob != jobID || oldLease != leaseID || oldAmount != amount {
				return ErrReservationConflict
			}
			return tx.QueryRow(ctx, `SELECT COALESCE(SUM(charged), 0) FROM runtime_budget_reservations WHERE job_id = $1`, jobID).Scan(&used)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var live bool
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM runtime_leases l JOIN runtime_jobs j ON j.id = l.job_id
			WHERE l.id = $2::uuid AND l.job_id = $1 AND l.ended_at IS NULL AND l.expires_at > clock_timestamp()
			  AND COALESCE(`+d.deadline("j")+` > clock_timestamp(), true)
			  AND j.state = 'leased' AND j.command = 'continue'
			  AND NOT EXISTS (SELECT 1 FROM runtime_kill_switches k WHERE k.scope IN ('global', 'team:' || j.team)))`, jobID, leaseID).Scan(&live)
		if err != nil {
			return err
		}
		if !live {
			return refuse(http.StatusGone, ReasonLeaseEnded, "lease is no longer held; stop the job")
		}
		if err = tx.QueryRow(ctx, `SELECT COALESCE(SUM(charged), 0) FROM runtime_budget_reservations WHERE job_id = $1`, jobID).Scan(&used); err != nil {
			return err
		}
		if used > JobBudgetCapMicroUSD-amount {
			over = true
			if _, err = tx.Exec(ctx, `UPDATE runtime_jobs SET command = 'kill', updated_at = now() WHERE id = $1`, jobID); err != nil {
				return err
			}
			return jobAudit(ctx, tx, caller{Kind: "System", Ident: "fleet-control"}, "job_kill", team, jobID,
				map[string]any{"reason": "job budget exceeded", "used_micro_usd": used, "requested_micro_usd": amount})
		}
		if _, err = tx.Exec(ctx, `INSERT INTO runtime_budget_reservations (reservation_id, job_id, lease_id, reserved, charged)
			VALUES ($1::uuid, $2, $3::uuid, $4, $4)`, reservationID, jobID, leaseID, amount); err != nil {
			return err
		}
		used += amount
		return nil
	})
	if err == nil && over {
		err = ErrJobBudgetExceeded
	}
	return used, err
}

// CloseReservation closes one call once. Repeating the same close is a no-op; any other second close is
// ErrReservationConflict, so a settle can never count twice or undo a kept hold.
func (d *DB) CloseReservation(ctx context.Context, reservationID, outcome string, actual int64) error {
	if validLease(reservationID) != nil || actual < 0 || actual > 1<<40 {
		return refuse(http.StatusBadRequest, ReasonInvalid, "invalid close")
	}
	if outcome != BudgetSettled && outcome != BudgetReleased && outcome != BudgetKept {
		return refuse(http.StatusBadRequest, ReasonInvalid, "invalid outcome")
	}
	if outcome != BudgetSettled && actual != 0 {
		return refuse(http.StatusBadRequest, ReasonInvalid, "only a settle carries a cost")
	}
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		var prev *string
		var charged int64
		err := tx.QueryRow(ctx, `SELECT outcome, charged FROM runtime_budget_reservations WHERE reservation_id = $1::uuid FOR UPDATE`, reservationID).Scan(&prev, &charged)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnknownReservation
		}
		if err != nil {
			return err
		}
		if prev != nil {
			if *prev == outcome && (outcome != BudgetSettled || charged == actual) {
				return nil
			}
			return ErrReservationConflict
		}
		_, err = tx.Exec(ctx, `UPDATE runtime_budget_reservations SET outcome = $3,
			charged = CASE $3 WHEN 'settled' THEN $2::bigint WHEN 'released' THEN 0 ELSE reserved END, closed_at = now()
			WHERE reservation_id = $1::uuid`, reservationID, actual, outcome)
		return err
	})
}

// JobBudgetUsed is the job's spend over every attempt: open and kept holds plus settled costs.
func (d *DB) JobBudgetUsed(ctx context.Context, jobID int64) (int64, error) {
	var used int64
	err := d.pool.QueryRow(ctx, `SELECT COALESCE(SUM(charged), 0) FROM runtime_budget_reservations WHERE job_id = $1`, jobID).Scan(&used)
	return used, err
}
