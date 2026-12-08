package api

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
)

// ?dryRun=All (#3717 point 11) runs the real handler in a transaction that is
// always rolled back. Parsing, validation, authz, the widening calculation and
// the 409 rules are the same code as a real write, so the two cannot drift.
// Rows, audit rows, idempotency entries and NOTIFY all go with the rollback;
// the audit log line is only written on COMMIT (store.AuditTracer). Slack
// notices are sent from Go and are skipped with isDryRun.

type dryRunKey struct{}

func isDryRun(ctx context.Context) bool { v, _ := ctx.Value(dryRunKey{}).(bool); return v }

// dryRunnable are the routes that take ?dryRun=All; every other route refuses it.
var dryRunnable = func() map[string]bool {
	ns := apisPrefix + "/namespaces/{namespace}/"
	return map[string]bool{
		"POST " + ns + "mcpservers": true, "PUT " + ns + "mcpservers/{name}": true,
		"POST " + ns + "agentprofiles": true, "PUT " + ns + "agentprofiles/{name}": true,
		"POST " + ns + "workloadbindings": true, "PUT " + ns + "workloadbindings/{name}": true,
		"POST " + ns + "repositorybindings": true,
	}
}()

// parseDryRun accepts no dryRun or exactly dryRun=All, and only where dryOK.
// Anything else is 400, so a client never believes a write was dry when it was
// not: a query Go cannot parse (it would drop the pair), several values, or a
// key that differs from dryRun only in case.
func parseDryRun(r *http.Request, dryOK bool) (bool, error) {
	// Unescaped first, so dry%52un is caught; a bad escape is parsed strictly too.
	if un, err := url.QueryUnescape(r.URL.RawQuery); err == nil && !strings.Contains(strings.ToLower(un), "dryrun") {
		return false, nil
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return false, stErr(http.StatusBadRequest, ReasonBadRequest, "the query string cannot be parsed")
	}
	for k := range q {
		if strings.EqualFold(k, "dryRun") && k != "dryRun" {
			return false, stErr(http.StatusBadRequest, ReasonBadRequest, "the parameter is dryRun")
		}
	}
	v, ok := q["dryRun"]
	switch {
	case !ok:
		return false, nil
	case len(v) != 1 || v[0] != "All":
		return false, stErr(http.StatusBadRequest, ReasonBadRequest, "dryRun must be All")
	case !dryOK:
		return false, stErr(http.StatusBadRequest, ReasonBadRequest, "dryRun is supported only on create and update of mcpservers, agentprofiles, workloadbindings and repositorybindings")
	}
	return true, nil
}

// dryRunGuard refuses dryRun before any route runs, so routes outside apisFor
// (operator, CI, runtime) never write on a request meant to be dry.
func dryRunGuard(next http.Handler, mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := mux.Handler(r)
		// Contract §1/§3: applysets accepts dryRun=All and ignores it; the mode comes from the token's event.
		if _, err := parseDryRun(r, dryRunnable[pattern] || pattern == "POST "+applySetsPath); err != nil {
			writeStatus(w, r, "", err)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// dryRun runs h against a DB whose queries go to one transaction, then rolls it back.
// The body is read and the answer buffered outside the transaction, so a slow
// client never holds a connection or a row lock.
// A sequence value (resource_version, audit_events.id) taken in it is not given back.
func dryRun(ctx context.Context, w http.ResponseWriter, r *http.Request, db *DB, h func(context.Context, http.ResponseWriter, *http.Request, *DB) error) error {
	body, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	r2 := r.Clone(ctx)
	// The handler sees the same bytes and the same error, so a 413 stays a 413.
	r2.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), errReader{readErr}))
	rec := httptest.NewRecorder()
	err := func() error {
		tx, err := db.pool.Begin(ctx)
		if err != nil {
			return err
		}
		rb := rollbackOnly{tx}
		// Also on panic: the deferred rollback runs before net/http recovers.
		defer func() { _ = rb.Rollback(context.WithoutCancel(ctx)) }()
		return h(context.WithValue(ctx, dryRunKey{}, true), rec, r2, &DB{pool: rb, maxRuntime: db.maxRuntime})
	}()
	maps.Copy(w.Header(), rec.Header())
	if rec.Body.Len() > 0 || rec.Code != http.StatusOK || err == nil {
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}
	return err
}

// rollbackOnly is the dry-run transaction: Commit is refused and counted, so
// nothing on the dry path can commit it, and a test sees it if anything tries.
type rollbackOnly struct{ pgx.Tx }

var dryRunCommits atomic.Int64

func (rollbackOnly) Commit(context.Context) error {
	dryRunCommits.Add(1)
	return errors.New("a dry run never commits")
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) {
	if e.err == nil {
		return 0, io.EOF
	}
	return 0, e.err
}

// Decision says whether the resource now waits for approval, and whose.
// Approvals holds Team, Operator, and Grant:<namespace>/<name> for each MCP
// server owner team whose grant an agent profile still needs.
type Decision struct {
	RequiresApproval bool
	Approvals        []string
}

// DecideWrite reads, in q, what the stored resource waits for. The write
// handlers call it right after the write, in the write's own transaction under
// dryRun, so the answer is the outcome of the real write path, not a second
// calculation of it.
func DecideWrite(ctx context.Context, q dbConn, kind, ns, name string) (Decision, error) {
	var d Decision
	switch kind {
	case "mcpservers":
		if err := q.QueryRow(ctx, `SELECT pending_version IS NOT NULL FROM servers WHERE namespace = $1 AND name = $2`, ns, name).Scan(&d.RequiresApproval); err != nil {
			return d, err
		}
		if d.RequiresApproval {
			d.Approvals = []string{"Operator"}
		}
	case "agentprofiles":
		var gen *int
		if err := q.QueryRow(ctx, `SELECT pending_generation FROM agent_profile_resources WHERE namespace = $1 AND name = $2`, ns, name).Scan(&gen); err != nil {
			return d, err
		}
		if gen == nil {
			return d, nil
		}
		var team, op bool
		var grants []string
		if err := q.QueryRow(ctx, `SELECT
			NOT EXISTS (SELECT 1 FROM agent_profile_team_approvals a JOIN agent_profile_generations g USING (namespace, name, generation)
				WHERE a.namespace = $1 AND a.name = $2 AND a.generation = $3 AND a.content_hash = g.spec_hash),
			agent_profile_needs_operator($1, $2, $3) AND NOT EXISTS (SELECT 1 FROM agent_profile_operator_approvals a JOIN agent_profile_generations g USING (namespace, name, generation)
				WHERE a.namespace = $1 AND a.name = $2 AND a.generation = $3 AND a.content_hash = g.spec_hash),
			ARRAY(SELECT k FROM agent_profile_generations g, jsonb_object_keys(g.grant_hashes) k
				WHERE g.namespace = $1 AND g.name = $2 AND g.generation = $3
				AND NOT EXISTS (SELECT 1 FROM agent_profile_grants a WHERE a.namespace = $1 AND a.name = $2 AND a.generation = $3 AND a.server = k) ORDER BY k)`,
			ns, name, *gen).Scan(&team, &op, &grants); err != nil {
			return d, err
		}
		d.Approvals = approvals(team, op)
		for _, g := range grants {
			d.Approvals = append(d.Approvals, "Grant:"+g)
		}
		d.RequiresApproval = true
	case "workloadbindings":
		var gen *int
		if err := q.QueryRow(ctx, `SELECT pending_generation FROM workload_binding_resources WHERE namespace = $1 AND name = $2`, ns, name).Scan(&gen); err != nil {
			return d, err
		}
		if gen == nil {
			return d, nil
		}
		approved := func(role string) (bool, error) {
			var ok bool
			err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM workload_binding_approvals a JOIN workload_binding_generations g USING (namespace, name, generation)
				WHERE a.namespace = $1 AND a.name = $2 AND a.generation = $3 AND a.role = $4 AND a.content_hash = g.spec_hash)`, ns, name, *gen, role).Scan(&ok)
			return ok, err
		}
		teamOK, err := approved("team")
		if err != nil {
			return d, err
		}
		opOK, err := approved("operator")
		if err != nil {
			return d, err
		}
		// needsOperator takes advisory locks: inside a transaction, released with it.
		var op bool
		if err = pgx.BeginFunc(ctx, q, func(tx pgx.Tx) error {
			var opErr error
			op, opErr = needsOperator(ctx, tx, ns, name, *gen)
			return opErr
		}); err != nil {
			return d, err
		}
		d.RequiresApproval, d.Approvals = true, approvals(!teamOK, op && !opOK)
	case "repositorybindings":
		if err := q.QueryRow(ctx, `SELECT revoked_at IS NULL AND approved_generation IS DISTINCT FROM generation FROM repository_bindings WHERE namespace = $1 AND name = $2`, ns, name).Scan(&d.RequiresApproval); err != nil {
			return d, err
		}
		if d.RequiresApproval {
			d.Approvals = []string{"Team"}
		}
	}
	return d, nil
}

func approvals(team, op bool) []string {
	var out []string
	if team {
		out = append(out, "Team")
	}
	if op {
		out = append(out, "Operator")
	}
	return out
}

// setDecision puts DecideWrite's answer in headers, so the object stays the
// same as without dryRun.
func setDecision(ctx context.Context, w http.ResponseWriter, db *DB, kind, ns, name string) error {
	d, err := DecideWrite(ctx, db.pool, kind, ns, name)
	if err != nil {
		return err
	}
	w.Header().Set("Fleet-Requires-Approval", strconv.FormatBool(d.RequiresApproval))
	w.Header().Set("Fleet-Approvals", strings.Join(d.Approvals, ","))
	return nil
}
