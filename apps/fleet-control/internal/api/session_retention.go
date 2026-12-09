package api

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/navikt/copilot/fleet-control/internal/store"
)

// Retention of closed agentøkter (okter-design part 10, F163, F175): content 30 days after closed_at,
// the rest 90 days after. Open agentøkter (closed_at NULL) never match.
const (
	retentionContentDays  = 30
	retentionMetadataDays = 90
)

var retentionFailures = promauto.NewCounter(prometheus.CounterOpts{
	Name: "fleet_control_session_retention_failures_total",
	Help: "Retention sweeps of closed agentøkter that failed.",
})

// retentionBatch bounds one transaction, so a backlog commits in parts instead of timing out whole.
var retentionBatch = 100

// RetentionResult counts what one sweep changed. Never content.
type RetentionResult struct {
	ContentSessions, Events, InputRequests int64
	DeletedSessions                        int64
}

// SweepSessionRetention blanks the content of agentøkter closed more than 30 days ago and deletes
// agentøkter closed more than 90 days ago with every row that hangs on them. Batches lock the
// agentøkt rows FOR UPDATE SKIP LOCKED, so two replicas never take the same agentøkt.
func (d *DB) SweepSessionRetention(ctx context.Context) (RetentionResult, error) {
	var total RetentionResult
	var errs []error
	// Each step runs even when the other fails, so a blocked deletion never keeps content past 30 days.
	for _, step := range []func(context.Context, *RetentionResult) (int, error){d.deleteSessionBatch, d.blankContentBatch} {
		sctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		for {
			n, err := step(sctx, &total)
			if err != nil {
				errs = append(errs, err)
				break
			}
			if n < retentionBatch {
				break
			}
		}
		cancel()
	}
	return total, errors.Join(errs...)
}

// liveRun excludes an agentøkt that still has a queued or running kjøring.
const liveRun = `NOT EXISTS (SELECT 1 FROM agent_runs r WHERE r.session_uid = s.uid AND r.state IN ('Queued', 'Running'))`

// blankContentBatch nulls title and message and empties event data and input request arguments.
// Type, time, ids, hashes and sizes stay (part 10). Arguments become '' and data '{}' rather than
// NULL, so the NOT NULL columns and the readers of every image in a rolling deploy keep working.
func (d *DB) blankContentBatch(ctx context.Context, total *RetentionResult) (int, error) {
	var n int
	var ev, ir int64
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT s.uid::text FROM agent_sessions s
			WHERE s.closed_at < now() - make_interval(days => $1) AND `+liveRun+`
			  AND (s.title IS NOT NULL OR s.message IS NOT NULL
			    OR EXISTS (SELECT 1 FROM agent_session_events e WHERE e.session_uid = s.uid AND e.data <> '{}'::jsonb)
			    OR EXISTS (SELECT 1 FROM agent_input_requests i WHERE i.session_uid = s.uid AND i.arguments <> ''))
			ORDER BY s.closed_at LIMIT $2 FOR UPDATE OF s SKIP LOCKED`, retentionContentDays, retentionBatch)
		if err != nil {
			return err
		}
		uids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil || len(uids) == 0 {
			return err
		}
		evTag, err := tx.Exec(ctx, `UPDATE agent_session_events SET data = '{}'::jsonb WHERE session_uid = ANY($1::uuid[]) AND data <> '{}'::jsonb`, uids)
		if err != nil {
			return err
		}
		irTag, err := tx.Exec(ctx, `UPDATE agent_input_requests SET arguments = '' WHERE session_uid = ANY($1::uuid[]) AND arguments <> ''`, uids)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE agent_sessions SET title = NULL, message = NULL WHERE uid = ANY($1::uuid[])`, uids); err != nil {
			return err
		}
		n, ev, ir = len(uids), evTag.RowsAffected(), irTag.RowsAffected()
		return retentionAudit(ctx, tx, map[string]any{"step": "content", "sessions": n, "events": ev, "input_requests": ir})
	})
	if err != nil {
		return 0, err
	}
	// Counted only after commit, so a rolled-back batch is never reported.
	total.ContentSessions += int64(n)
	total.Events += ev
	total.InputRequests += ir
	return n, nil
}

// deleteSessionBatch deletes agentøkter closed more than 90 days ago, children first in foreign key
// order. audit_events has no foreign key and keeps its own 90 days on `at` (store.PruneAudit).
func (d *DB) deleteSessionBatch(ctx context.Context, total *RetentionResult) (int, error) {
	n, deleted := 0, 0
	err := pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT s.uid::text FROM agent_sessions s WHERE s.closed_at < now() - make_interval(days => $1)
			  AND `+liveRun+`
			ORDER BY s.closed_at LIMIT $2 FOR UPDATE OF s SKIP LOCKED`, retentionMetadataDays, retentionBatch)
		if err != nil {
			return err
		}
		uids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil || len(uids) == 0 {
			return err
		}
		// A late budget settlement (CloseCall) locks the run before the agentøkt. Lock the runs without
		// waiting and leave out an agentøkt whose run another transaction holds, so the two never deadlock.
		// Compared per run: one free run must not hide a held sibling.
		rows, err = tx.Query(ctx, `WITH l AS MATERIALIZED (SELECT uid FROM agent_runs WHERE session_uid = ANY($1::uuid[]) FOR UPDATE SKIP LOCKED)
			SELECT DISTINCT session_uid::text FROM agent_runs WHERE session_uid = ANY($1::uuid[]) AND uid NOT IN (SELECT uid FROM l)`, uids)
		if err != nil {
			return err
		}
		held, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		selected := len(uids)
		uids = slices.DeleteFunc(uids, func(u string) bool { return slices.Contains(held, u) })
		if len(uids) == 0 {
			return nil
		}
		// A full batch with some held still means more may be waiting; a batch of only held ones stops.
		n = selected
		const runs = `(SELECT uid FROM agent_runs WHERE session_uid = ANY($1::uuid[]))`
		for _, q := range []string{
			`DELETE FROM run_budget_calls WHERE run_uid IN ` + runs,
			`DELETE FROM run_budget_reservations WHERE session_uid = ANY($1::uuid[]) OR run_uid IN ` + runs,
			`DELETE FROM run_tokens WHERE run_uid IN ` + runs,
			`DELETE FROM run_leases WHERE run_uid IN ` + runs,
			`DELETE FROM agent_session_events WHERE session_uid = ANY($1::uuid[])`,
			`DELETE FROM agent_input_requests WHERE session_uid = ANY($1::uuid[])`,
			`DELETE FROM agent_runs WHERE session_uid = ANY($1::uuid[])`,
			`DELETE FROM agent_sessions WHERE uid = ANY($1::uuid[])`,
		} {
			if _, err = tx.Exec(ctx, q, uids); err != nil {
				return err
			}
		}
		deleted = len(uids)
		return retentionAudit(ctx, tx, map[string]any{"step": "metadata", "sessions": deleted})
	})
	if err != nil {
		return 0, err
	}
	total.DeletedSessions += int64(deleted)
	return n, nil
}

func retentionAudit(ctx context.Context, tx pgx.Tx, detail map[string]any) error {
	return store.InsertAudit(ctx, tx, store.AuditRow{Actor: runSystem.Ident, ActorKind: "System",
		Action: "session_retention", ResourceKind: "AgentSession", Detail: detail})
}

// retentionLoop runs the sweep every interval until ctx ends. A failure is counted and logged; the
// next tick tries again.
func retentionLoop(ctx context.Context, d *DB, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		r, err := d.SweepSessionRetention(ctx)
		if err != nil && ctx.Err() == nil {
			retentionFailures.Inc()
			slog.Warn("agentøkt retention sweep failed", "error", err)
		}
		if r != (RetentionResult{}) {
			slog.Info("agentøkt retention sweep", "content_sessions", r.ContentSessions, "events", r.Events,
				"input_requests", r.InputRequests, "deleted_sessions", r.DeletedSessions)
		}
	}
}

// retentionIntervalFromEnv reads FLEET_SESSION_RETENTION_INTERVAL (1m to 24h, default 1h).
func retentionIntervalFromEnv() (time.Duration, error) {
	raw := os.Getenv("FLEET_SESSION_RETENTION_INTERVAL")
	if raw == "" {
		return time.Hour, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < time.Minute || d > 24*time.Hour {
		return 0, errors.New("FLEET_SESSION_RETENTION_INTERVAL must be a duration from 1m to 24h")
	}
	return d, nil
}
