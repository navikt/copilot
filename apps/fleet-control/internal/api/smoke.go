package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/store"
)

// The dev smoke (fleet-smoke design in copilot-intern): an app token from fleet-smoke acts as a synthetic
// member of smokeTeam only. Its Kind is Application, so it never passes checkUser or Operator and never
// counts as a person.
const (
	smokeTeam  = "smoke-fleet"
	smokeIdent = "smoke:fleet-smoke"
)

// smokeRoutes is every route the smoke may call. Exact mux patterns; a route not here is 403, so a new
// route stays closed to the smoke until it is listed. Every pattern with {namespace} also needs smokeTeam.
var smokeRoutes = func() map[string]bool {
	ns := apisPrefix + "/namespaces/{namespace}/"
	m := map[string]bool{"GET " + apisPrefix + "/{$}": true, "GET " + apisPrefix + "/whoami": true}
	for _, p := range []string{
		"GET " + ns + "mcpservers", "POST " + ns + "mcpservers", "GET " + ns + "mcpservers/{name}",
		"PUT " + ns + "mcpservers/{name}", "GET " + ns + "mcpservers/{name}/generations/{n}",
		"GET " + ns + "mcpservers/{name}/history", "POST " + ns + "mcpservers/{name}/revocation",
		"GET " + ns + "agentprofiles", "POST " + ns + "agentprofiles", "GET " + ns + "agentprofiles/{name}",
		"PUT " + ns + "agentprofiles/{name}", "GET " + ns + "agentprofiles/{name}/generations/{n}",
		"GET " + ns + "agentprofiles/{name}/history", "POST " + ns + "agentprofiles/{name}/approval",
		"POST " + ns + "agentprofiles/{name}/revocation",
		// Pause: only the team switch, never global or ci, which act cluster-wide.
		"GET " + ns + "killswitches/team", "POST " + ns + "killswitches/team/engage", "POST " + ns + "killswitches/team/release",
	} {
		m[p] = true
	}
	return m
}()

// smokeAllowed reports whether the smoke may call r: a listed pattern, and smokeTeam as namespace when the
// pattern has one. The namespace must be present for every listed pattern that names it.
func smokeAllowed(r *http.Request) bool {
	if !smokeRoutes[r.Pattern] {
		return false
	}
	ns := r.PathValue("namespace")
	return ns == smokeTeam || (ns == "" && (r.Pattern == "GET "+apisPrefix+"/{$}" || r.Pattern == "GET "+apisPrefix+"/whoami"))
}

// checkSmoke refuses the smoke outside smokeAllowed with 403 and audits the refusal.
func (s *server) checkSmoke(ctx context.Context, r *http.Request, c caller) error {
	if smokeAllowed(r) {
		return nil
	}
	s.auditSmokeDenied(ctx, r, c)
	return stErr(http.StatusForbidden, ReasonForbidden, "the smoke may act only in team %s", smokeTeam)
}

// auditSmokeDenied writes the smoke's 403 to audit_events. Without the database it only logs: the
// refusal stands either way.
func (s *server) auditSmokeDenied(ctx context.Context, r *http.Request, c caller) {
	var db *DB
	if box := s.store.Load(); box != nil {
		db, _ = box.snapshotStore.(*DB)
	}
	row := store.AuditRow{Actor: c.Ident, ActorKind: "Application", ActorOid: c.Oid, ActorClientID: c.Azp, Action: "smoke_forbidden",
		Namespace: r.PathValue("namespace"), Name: r.PathValue("name"), Detail: map[string]any{"route": r.Pattern, "method": r.Method}}
	if db == nil {
		slog.WarnContext(ctx, "smoke refused; audit_events unavailable", "route", r.Pattern)
		return
	}
	if err := pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error { return store.InsertAudit(ctx, tx, row) }); err != nil {
		slog.WarnContext(ctx, "audit of smoke refusal failed", "route", r.Pattern, "error", err)
	}
}
