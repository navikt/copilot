package api

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/jackc/pgx/v5"
)

// budgetLimits are the spend caps of one kjøring and one agentøkt, in micro-USD.
type budgetLimits struct{ Run, Session int64 }

// purposeLimits is keyed by agent_sessions.purpose, which only fleet-control sets. A purpose with no
// entry has no budget: its runs are killed at claim (fail closed).
// shortcut: Production only, constants; Test limits arrive as config with AgentStudio drafts.
var purposeLimits = map[string]budgetLimits{
	"Production": {Run: 5_000_000, Session: 25_000_000},
}

// maxCallMicroUSD bounds one call's amount so sums stay far from int64 overflow.
const maxCallMicroUSD int64 = 1 << 40

// Ledger errors: exceeded kills the run; conflict means a reservation ID came back with other values.
var (
	ErrRunBudgetExceeded   = errors.New("run budget exceeded")
	ErrReservationConflict = errors.New("reservation ID reused with other values")
)

// Budget operations on one model call.
const (
	BudgetReserve = "reserve"
	BudgetSettle  = "settle"  // charged becomes the actual cost, overrun included
	BudgetRelease = "release" // refused before any charge could exist: charged becomes 0
)

// sessionSpendSQL is what an agentøkt has spent or holds: settled runs at their cost, live runs at their hold.
const sessionSpendSQL = `SELECT COALESCE(SUM(COALESCE(settled_micro_usd, reserved_micro_usd)), 0) FROM run_budget_reservations WHERE session_uid = $1`

// reserveRun holds the run's budget at claim: the run cap, or what is left of the session cap if that
// is less. The session row is locked, so two runs of one session cannot both pass the cap. It returns
// false, having killed the run and closed the session, when nothing is left. The caller holds the run
// row lock.
func reserveRun(ctx context.Context, tx pgx.Tx, by caller, runUID, leaseID string) (bool, error) {
	var session, purpose string
	if err := tx.QueryRow(ctx, `SELECT s.uid::text, s.purpose FROM agent_sessions s JOIN agent_runs r ON r.session_uid = s.uid
		WHERE r.uid = $1 FOR UPDATE OF s`, runUID).Scan(&session, &purpose); err != nil {
		return false, err
	}
	lim := purposeLimits[purpose]
	var spent int64
	if err := tx.QueryRow(ctx, sessionSpendSQL, session).Scan(&spent); err != nil {
		return false, err
	}
	hold := min(lim.Run, lim.Session-spent)
	if hold <= 0 {
		if _, err := endRun(ctx, tx, by, runUID, RunKilled, ReasonRunBudgetExceeded, "", map[string]any{"session_spent_micro_usd": spent}); err != nil {
			return false, err
		}
		return false, closeOverBudget(ctx, tx, session, runUID, -1)
	}
	_, err := tx.Exec(ctx, `INSERT INTO run_budget_reservations (run_uid, session_uid, lease_id, reserved_micro_usd) VALUES ($1, $2, $3, $4)`,
		runUID, session, leaseID, hold)
	return true, err
}

// runCharged is the sum the run's calls have charged: open calls at their hold, closed at their cost.
func runCharged(ctx context.Context, tx pgx.Tx, runUID string) (used int64, err error) {
	err = tx.QueryRow(ctx, `SELECT COALESCE(SUM(charged_micro_usd), 0) FROM run_budget_calls WHERE run_uid = $1`, runUID).Scan(&used)
	return used, err
}

// settleRun closes the run's reservation at what its calls charged; endRun calls it once per run. A
// call still open stays charged at its hold until the proxy closes it. An agentøkt whose spend reaches
// its cap is closed BudgetExceeded.
func settleRun(ctx context.Context, tx pgx.Tx, runUID string) error {
	session, purpose, err := lockRunSession(ctx, tx, runUID)
	if err != nil {
		return err
	}
	used, err := runCharged(ctx, tx, runUID)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE run_budget_reservations SET settled_micro_usd = $2, closed_at = now() WHERE run_uid = $1 AND closed_at IS NULL`, runUID, used)
	if err != nil || tag.RowsAffected() == 0 {
		return err // never claimed, or already settled
	}
	if _, err = tx.Exec(ctx, `UPDATE agent_runs SET budget_used_micro_usd = $2 WHERE uid = $1`, runUID, used); err != nil {
		return err
	}
	return closeOverBudget(ctx, tx, session, runUID, purposeLimits[purpose].Session)
}

// lockRunSession locks the session row of runUID, before any reservation or call row (the lock order in
// runs.go), and returns it with its purpose.
func lockRunSession(ctx context.Context, tx pgx.Tx, runUID string) (session, purpose string, err error) {
	err = tx.QueryRow(ctx, `SELECT s.uid::text, s.purpose FROM agent_sessions s JOIN agent_runs r ON r.session_uid = s.uid WHERE r.uid = $1 FOR UPDATE OF s`,
		runUID).Scan(&session, &purpose)
	return session, purpose, err
}

// closeOverBudget closes an open agentøkt BudgetExceeded when its spend has reached limit (any spend when
// limit < 0). Like every close, it ends the stream and expires pending input requests. The session row is
// locked first (after the caller's run row), so two settlements of one agentøkt read the spend in turn. It
// leaves the agentøkt open while a kjøring other than runUID is Queued or Running: that kjøring's own
// settlement closes it, and closing now would strand it unclaimable or unfinishable.
func closeOverBudget(ctx context.Context, tx pgx.Tx, session, runUID string, limit int64) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_sessions WHERE uid = $1 FOR UPDATE`, session); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE agent_sessions SET closed_at = now(), closed_reason = 'BudgetExceeded'
		WHERE uid = $1 AND closed_at IS NULL AND ($2 < 0 OR (`+sessionSpendSQL+`) >= $2)
		AND NOT EXISTS (SELECT 1 FROM agent_runs r WHERE r.session_uid = $1 AND r.uid <> $3::uuid AND r.state IN ('Queued', 'Running'))`, session, limit, runUID)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return closeSessionExtras(ctx, tx, runSystem, session, "BudgetExceeded")
}

// lockBudgetRun locks the run row for a call operation and reports whether (runUID, leaseID) is a live
// pair. An unknown run is 404.
func lockBudgetRun(ctx context.Context, tx pgx.Tx, runUID, leaseID string) (live bool, err error) {
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(`+killSwitchLock+`)`); err != nil {
		return false, err
	}
	var one int
	err = tx.QueryRow(ctx, `SELECT 1 FROM agent_runs WHERE uid = $1::uuid FOR UPDATE`, runUID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, errV1NotFound
	}
	if err != nil {
		return false, err
	}
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 `+liveLeaseFrom+`)`, runUID, leaseID).Scan(&live)
	return live, err
}

// Reserve holds amount for one model call against the run's reservation. Run row locked, so parallel
// calls are serialised. A stale pair is 410. Over the hold kills the run BudgetExceeded. Retrying an
// open call with the same values returns the spend without a second charge.
func (d *DB) Reserve(ctx context.Context, runUID, leaseID, callID string, amount int64) (used, hold int64, err error) {
	if amount <= 0 || amount > maxCallMicroUSD || !uuidRegex.MatchString(runUID) || !uuidRegex.MatchString(leaseID) || !uuidRegex.MatchString(callID) {
		return 0, 0, refuse(http.StatusBadRequest, ReasonBadRequest, "invalid reservation")
	}
	over := false
	err = pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		var live bool
		live, err = lockBudgetRun(ctx, tx, runUID, leaseID)
		if err != nil {
			return err
		}
		if !live {
			return errLeaseGone
		}
		if err = tx.QueryRow(ctx, `SELECT reserved_micro_usd FROM run_budget_reservations WHERE run_uid = $1 AND lease_id = $2 AND closed_at IS NULL`,
			runUID, leaseID).Scan(&hold); errors.Is(err, pgx.ErrNoRows) {
			return errLeaseGone
		} else if err != nil {
			return err
		}
		var oldRun, oldLease string
		var oldAmount int64
		var open bool
		err = tx.QueryRow(ctx, `SELECT run_uid::text, lease_id::text, reserved_micro_usd, outcome IS NULL FROM run_budget_calls WHERE id = $1::uuid`, callID).
			Scan(&oldRun, &oldLease, &oldAmount, &open)
		switch {
		case err == nil && (oldRun != runUID || !open):
			return errV1NotFound
		case err == nil && (oldLease != leaseID || oldAmount != amount):
			return ErrReservationConflict
		case err == nil:
			used, err = runCharged(ctx, tx, runUID)
			return err
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		if used, err = runCharged(ctx, tx, runUID); err != nil {
			return err
		}
		if used > hold-amount { // no overflow: both bounded by maxCallMicroUSD sums
			over = true
			_, err = endRun(ctx, tx, runSystem, runUID, RunKilled, ReasonRunBudgetExceeded, "", map[string]any{"used_micro_usd": used, "requested_micro_usd": amount})
			return err
		}
		tag, insErr := tx.Exec(ctx, `INSERT INTO run_budget_calls (id, run_uid, lease_id, reserved_micro_usd, charged_micro_usd)
			VALUES ($1::uuid, $2, $3::uuid, $4, $4) ON CONFLICT (id) DO NOTHING`, callID, runUID, leaseID, amount)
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
		err = ErrRunBudgetExceeded
	}
	return used, hold, err
}

// CloseCall settles or releases one call once. It works after the run has ended: the spend happened,
// and a settled reservation is recomputed. A cost above the hold kills a live run but still counts.
// Repeating the same close is a no-op; any other second close is ErrReservationConflict.
func (d *DB) CloseCall(ctx context.Context, runUID, leaseID, callID, op string, actual int64) (used, hold int64, err error) {
	if !uuidRegex.MatchString(runUID) || !uuidRegex.MatchString(leaseID) || !uuidRegex.MatchString(callID) || actual < 0 || actual > maxCallMicroUSD ||
		(op != BudgetSettle && op != BudgetRelease) || (op == BudgetRelease && actual != 0) {
		return 0, 0, refuse(http.StatusBadRequest, ReasonBadRequest, "invalid close")
	}
	outcome := map[string]string{BudgetSettle: "settled", BudgetRelease: "released"}[op]
	err = pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		var live bool
		live, err = lockBudgetRun(ctx, tx, runUID, leaseID)
		if err != nil {
			return err
		}
		var session, purpose string
		if session, purpose, err = lockRunSession(ctx, tx, runUID); err != nil {
			return err
		}
		var prev *string
		var charged int64
		err = tx.QueryRow(ctx, `SELECT c.outcome, c.charged_micro_usd, b.reserved_micro_usd FROM run_budget_calls c JOIN run_budget_reservations b ON b.run_uid = c.run_uid
			WHERE c.id = $1::uuid AND c.run_uid = $2 AND c.lease_id = $3::uuid FOR UPDATE OF c`, callID, runUID, leaseID).Scan(&prev, &charged, &hold)
		if errors.Is(err, pgx.ErrNoRows) {
			return errV1NotFound
		}
		if err != nil {
			return err
		}
		if prev != nil {
			if *prev != outcome || (op == BudgetSettle && charged != actual) {
				return ErrReservationConflict
			}
			used, err = runCharged(ctx, tx, runUID)
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE run_budget_calls SET outcome = $2, charged_micro_usd = $3, closed_at = now() WHERE id = $1::uuid`,
			callID, outcome, actual); err != nil {
			return err
		}
		if used, err = runCharged(ctx, tx, runUID); err != nil {
			return err
		}
		// A run that has ended keeps its settlement current; the sum makes this idempotent. Ended means its
		// reservation is settled and its state final, not only that the lease is no longer live.
		err = tx.QueryRow(ctx, `WITH b AS (UPDATE run_budget_reservations SET settled_micro_usd = $2 WHERE run_uid = $1 AND closed_at IS NOT NULL RETURNING run_uid),
			r AS (UPDATE agent_runs SET budget_used_micro_usd = $2 WHERE uid IN (SELECT run_uid FROM b) AND state IN ('Succeeded', 'Failed', 'Killed') RETURNING uid)
			SELECT 1 FROM r`, runUID, used).Scan(new(int))
		ended := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		err = nil
		if live && used > hold {
			_, err = endRun(ctx, tx, runSystem, runUID, RunKilled, ReasonRunBudgetExceeded, "", map[string]any{"used_micro_usd": used, "call": callID})
		}
		if err != nil || !ended {
			return err
		}
		// A late charge on an ended run can still take the agentøkt to its cap: close it like settleRun would.
		return closeOverBudget(ctx, tx, session, runUID, purposeLimits[purpose].Session)
	})
	return used, hold, err
}

type budgetStore interface {
	Reserve(ctx context.Context, runUID, leaseID, callID string, amount int64) (int64, int64, error)
	CloseCall(ctx context.Context, runUID, leaseID, callID, op string, actual int64) (int64, int64, error)
}

// BudgetRequest is the body of POST /internal/v1/runtime/leases/budget. amount is the hold on reserve,
// the actual cost on settle and 0 on release. Caps are never read from the request.
type BudgetRequest struct {
	Op            string `json:"op"`
	RunUID        string `json:"run_uid"`
	LeaseID       string `json:"lease_id"`
	ReservationID string `json:"reservation_id"`
	Amount        int64  `json:"amount_micro_usd"`
}

// BudgetResponse is the run's spend after the operation and the hold it may spend up to.
type BudgetResponse struct {
	Used int64 `json:"used_micro_usd"`
	Cap  int64 `json:"cap_micro_usd"`
}

// budget serves the Vertex proxy (route table: fleet-gateway-runtime only). Over the cap is 403
// budget_exceeded; a stale pair on reserve is 410; an unknown run or call is 404.
func (s *server) budget(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	bs, _ := s.runs().(budgetStore)
	if bs == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	var req BudgetRequest
	if err := decodeBody(w, r, &req); err != nil {
		writeAPIError(w, "budget", err)
		return
	}
	ctx, cancel := dbCtx(r)
	defer cancel()
	var used, hold int64
	var err error
	if req.Op == BudgetReserve {
		used, hold, err = bs.Reserve(ctx, req.RunUID, req.LeaseID, req.ReservationID, req.Amount)
	} else {
		used, hold, err = bs.CloseCall(ctx, req.RunUID, req.LeaseID, req.ReservationID, req.Op, req.Amount)
	}
	switch {
	case errors.Is(err, ErrRunBudgetExceeded):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"code":"budget_exceeded"}`)
	case errors.Is(err, ErrReservationConflict):
		http.Error(w, "reservation ID reused with other values", http.StatusConflict)
	case err != nil:
		writeAPIError(w, "budget", err)
	default:
		writeJSON(w, BudgetResponse{Used: used, Cap: hold})
	}
}
