package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

// operatorRoutes mounts the kill switch for the operator group (00-helhet
// part 9 B1): a person's OBO token from my-copilot whose groups claim holds
// the operator group. No Console lookup, so a Console outage cannot block a
// stop. engage never takes a resourceVersion: two operators or a stale tab
// must never get 409 on a stop.
func (s *server) operatorRoutes(mux *http.ServeMux, a *auth.Authz, adminClientID string) {
	for pattern, h := range map[string]func(http.ResponseWriter, *http.Request, caller, *DB) error{
		"GET " + apisPrefix + "/killswitches":                                      listKillSwitches,
		"POST " + apisPrefix + "/killswitches/global/engage":                       setKillSwitch("global", true),
		"POST " + apisPrefix + "/killswitches/global/release":                      setKillSwitch("global", false),
		"POST " + apisPrefix + "/namespaces/{namespace}/killswitches/team/engage":  setKillSwitch("team", true),
		"POST " + apisPrefix + "/namespaces/{namespace}/killswitches/team/release": setKillSwitch("team", false),
	} {
		mux.HandleFunc(pattern, s.operator(a, adminClientID, h))
	}
}

// operator guards an operator route. Every step fails closed: no valid person
// token is 401, a token without the group 403, Texas or the database down 503.
func (s *server) operator(a *auth.Authz, adminClientID string, h func(http.ResponseWriter, *http.Request, caller, *DB) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		ident, oid, err := a.Operator(ctx, r.Header.Get("Authorization"), adminClientID, s.operatorGroup)
		switch {
		case errors.Is(err, auth.ErrUnauthorized):
			writeStatus(w, r, "killswitches", stErr(http.StatusUnauthorized, ReasonPersonTokenRequired, "a person's token from my-copilot is required"))
			return
		case errors.Is(err, auth.ErrForbidden):
			writeStatus(w, r, "killswitches", stErr(http.StatusForbidden, ReasonNotOperatorTeam, "the kill switch is for the operator group"))
			return
		case err != nil:
			writeStatus(w, r, "killswitches", err)
			return
		}
		if ns := r.PathValue("namespace"); ns != "" && !dnsLabelRegex.MatchString(ns) {
			writeStatus(w, r, "killswitches", stErr(http.StatusBadRequest, ReasonBadRequest, "namespace must be a lowercase DNS label"))
			return
		}
		var db *DB
		if box := s.store.Load(); box != nil {
			db, _ = box.snapshotStore.(*DB)
		}
		if db == nil {
			writeStatus(w, r, "killswitches", errDBUnavailable)
			return
		}
		writeStatus(w, r, "killswitches", h(w, r.WithContext(ctx), caller{Ident: ident, Oid: oid, Azp: adminClientID}, db))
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
		if err := db.SetKillSwitch(r.Context(), c, target, on, body.Reason, true); err != nil {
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
		SetBy         string    `json:"setBy"`
		SetAt         time.Time `json:"setAt"`
		SetByOperator bool      `json:"setByOperator"`
	}
	rows, err := db.pool.Query(r.Context(), `SELECT scope, reason, set_by, set_at, set_by_operator FROM runtime_kill_switches ORDER BY scope`)
	if err != nil {
		return err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (item, error) {
		var i item
		return i, row.Scan(&i.Scope, &i.Reason, &i.SetBy, &i.SetAt, &i.SetByOperator)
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
