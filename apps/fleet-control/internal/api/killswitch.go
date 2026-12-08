package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// operatorRoutes mounts the kill switch for the operator group (00-helhet
// part 9 B1): a person's OBO token from my-copilot whose groups claim holds
// the operator group. No Console lookup, so a Console outage cannot block a
// stop. engage never takes a resourceVersion: two operators or a stale tab
// must never get 409 on a stop.
func (s *server) operatorRoutes(g gate) {
	for pattern, h := range map[string]func(http.ResponseWriter, *http.Request, caller, *DB) error{
		"GET " + apisPrefix + "/killswitches":                                      listKillSwitches,
		"POST " + apisPrefix + "/killswitches/global/engage":                       setKillSwitch("global", true),
		"POST " + apisPrefix + "/killswitches/global/release":                      setKillSwitch("global", false),
		"POST " + apisPrefix + "/namespaces/{namespace}/killswitches/team/engage":  setKillSwitch("team", true),
		"POST " + apisPrefix + "/namespaces/{namespace}/killswitches/team/release": setKillSwitch("team", false),
	} {
		g.handle(pattern, s.operator(h))
	}
}

// operator runs an operator route that routeTable admitted (token and group checked in gate.authorize).
// Anything else is 403; a bad namespace 400, the database down 503.
func (s *server) operator(h func(http.ResponseWriter, *http.Request, caller, *DB) error) http.HandlerFunc {
	return s.operatorKind("killswitches", h)
}

func (s *server) operatorKind(kind string, h func(http.ResponseWriter, *http.Request, caller, *DB) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := callerOf(r.Context())
		if c == nil || c.typ != callerOperatorGroup {
			writeStatus(w, r, kind, stErr(http.StatusForbidden, ReasonNotOperatorTeam, "this route is for the operator group"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if ns := r.PathValue("namespace"); ns != "" && !dnsLabelRegex.MatchString(ns) {
			writeStatus(w, r, kind, stErr(http.StatusBadRequest, ReasonBadRequest, "namespace must be a lowercase DNS label"))
			return
		}
		var db *DB
		if box := s.store.Load(); box != nil {
			db, _ = box.snapshotStore.(*DB)
		}
		if db == nil {
			writeStatus(w, r, kind, errDBUnavailable)
			return
		}
		writeStatus(w, r, kind, h(w, r.WithContext(context.WithValue(ctx, actorCtxKey{}, actorCtx{c.oid, s.operatorTeam})), caller{Ident: c.ident, Oid: c.oid, Azp: c.azp}, db))
	}
}

// setKillSwitch engages or releases one switch and answers with the list.
// The body is {"reason": "..."}. The operator mark is set, so only the
// operator group can release it.
func setKillSwitch(scope string, on bool) func(http.ResponseWriter, *http.Request, caller, *DB) error {
	return func(w http.ResponseWriter, r *http.Request, c caller, db *DB) error {
		var body struct {
			Reason string `json:"reason"`
		}
		if err := decodeBody(w, r, &body); err != nil {
			return err
		}
		if body.Reason = strings.TrimSpace(body.Reason); body.Reason == "" || len(body.Reason) > 500 {
			return refuse(http.StatusBadRequest, ReasonReasonRequired, "reason must be 1 to 500 characters")
		}
		target := scope
		if target == "team" {
			target = "team:" + r.PathValue("namespace")
		}
		if err := db.SetKillSwitch(r.Context(), c, target, on, body.Reason); err != nil {
			return err
		}
		// The change is committed: a failed read afterwards must not look like a failed stop.
		if err := listKillSwitches(w, r, c, db); err != nil {
			writeObject(w, http.StatusOK, map[string]any{"apiVersion": "v1", "kind": "Status", "status": "Success"})
		}
		return nil
	}
}

// listKillSwitches returns every active switch. A read error is 503, never an
// empty list: the UI must not show "off" for a switch it could not read.
func listKillSwitches(w http.ResponseWriter, r *http.Request, _ caller, db *DB) error {
	type item struct {
		Scope         string    `json:"scope"`
		Reason        string    `json:"reason"`
		SetBy         *Actor    `json:"setBy,omitempty"`
		SetAt         time.Time `json:"setAt"`
		SetByOperator bool      `json:"setByOperator"`
	}
	rows, err := db.pool.Query(r.Context(), `SELECT k.scope, k.reason, k.set_by, COALESCE((SELECT p.name FROM person_names p WHERE p.ident = k.set_by), ''), k.set_at, k.set_by_operator
		FROM runtime_kill_switches k ORDER BY k.scope`)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (item, error) {
		var i item
		var by, display string
		scanErr := row.Scan(&i.Scope, &i.Reason, &by, &display, &i.SetAt, &i.SetByOperator)
		team, _ := strings.CutPrefix(i.Scope, "team:")
		if i.SetByOperator || i.Scope == "global" {
			team = operatorTeamOf(r.Context())
		}
		i.SetBy = newActor(r.Context(), "User", by, "", display, team)
		return i, scanErr
	})
	if err != nil {
		return err
	}
	if items == nil {
		items = []item{}
	}
	writeObject(w, http.StatusOK, map[string]any{"apiVersion": apiGroupVersion, "kind": "KillSwitchList", "items": items})
	return nil
}
