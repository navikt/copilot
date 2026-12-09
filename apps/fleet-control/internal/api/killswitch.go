package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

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
		"GET " + apisPrefix + "/killswitches/global":                               getKillSwitch("global"),
		"GET " + apisPrefix + "/killswitches/ci":                                   getKillSwitch("ci"),
		"GET " + apisPrefix + "/namespaces/{namespace}/killswitches/team":          getKillSwitch("team"),
		"POST " + apisPrefix + "/killswitches/global/engage":                       setKillSwitch("global", true),
		"POST " + apisPrefix + "/killswitches/global/release":                      setKillSwitch("global", false),
		"POST " + apisPrefix + "/killswitches/ci/engage":                           setKillSwitch("ci", true),
		"POST " + apisPrefix + "/killswitches/ci/release":                          setKillSwitch("ci", false),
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
		if c == nil || (c.typ != callerOperatorGroup && (c.typ != callerSmoke || !smokeAllowed(r))) {
			if c != nil && c.typ == callerSmoke {
				s.auditSmokeDenied(r.Context(), r, c.asCaller())
			}
			writeStatus(w, r, kind, stErr(http.StatusForbidden, ReasonNotOperatorTeam, "this route is for the operator group"))
			return
		}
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
		if r.Method != http.MethodGet && c.name != "" {
			// A missing name only costs the UI a fallback to the team. Its own short deadline, before the
			// stop's: a slow name write must never delay or block an engage.
			nctx, ncancel := context.WithTimeout(r.Context(), time.Second)
			if err := db.rememberName(nctx, c.ident, c.name); err != nil {
				slog.WarnContext(nctx, "store display name failed", "error", err)
			}
			ncancel()
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		writeStatus(w, r, kind, h(w, r.WithContext(context.WithValue(ctx, actorCtxKey{}, actorCtx{c.oid, s.operatorTeam})), c.asCaller(), db))
	}
}

// setKillSwitch engages or releases one switch and answers with that switch.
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
		if body.Reason = strings.TrimSpace(body.Reason); body.Reason == "" || utf8.RuneCountInString(body.Reason) > 250 {
			return refuse(http.StatusBadRequest, ReasonReasonRequired, "reason must be 1 to 250 characters")
		}
		target := switchScope(scope, r)
		if err := db.SetKillSwitch(r.Context(), c, target, on, body.Reason); err != nil {
			return err
		}
		// The change is committed: a failed read afterwards must not look like a failed stop.
		if ks, err := readKillSwitches(r, db, target); err == nil && len(ks) == 1 {
			writeObject(w, http.StatusOK, ks[0])
			return nil
		}
		writeObject(w, http.StatusOK, map[string]any{"apiVersion": "v1", "kind": "Status", "status": "Success"})
		return nil
	}
}

func switchScope(scope string, r *http.Request) string {
	if scope == "team" {
		return "team:" + r.PathValue("namespace")
	}
	return scope
}

// getKillSwitch answers one switch, engaged or not. Off is a state, not a missing object.
func getKillSwitch(scope string) func(http.ResponseWriter, *http.Request, caller, *DB) error {
	return func(w http.ResponseWriter, r *http.Request, _ caller, db *DB) error {
		ks, err := readKillSwitches(r, db, switchScope(scope, r))
		if err != nil {
			return err
		}
		writeObject(w, http.StatusOK, ks[0])
		return nil
	}
}

// KillSwitch is one switch: metadata.name global or ci (cluster) or team in the team's namespace.
type KillSwitch struct {
	APIVersion string           `json:"apiVersion"`
	Kind       string           `json:"kind"`
	Metadata   ObjectMeta       `json:"metadata"`
	Status     KillSwitchStatus `json:"status"`
}

// KillSwitchStatus is empty apart from engaged when the switch is off.
type KillSwitchStatus struct {
	Engaged       bool       `json:"engaged"`
	Reason        string     `json:"reason,omitempty"`
	SetBy         *Actor     `json:"setBy,omitempty"`
	SetAt         *time.Time `json:"setAt,omitempty"`
	SetByOperator *bool      `json:"setByOperator,omitempty"`
}

func newKillSwitch(scope string) KillSwitch {
	k := KillSwitch{APIVersion: apiGroupVersion, Kind: "KillSwitch", Metadata: ObjectMeta{Name: scope}}
	if team, ok := strings.CutPrefix(scope, "team:"); ok {
		k.Metadata = ObjectMeta{Name: "team", Namespace: team}
	}
	return k
}

// readKillSwitches reads the active switches, or exactly one switch (engaged or not) when scope is set.
func readKillSwitches(r *http.Request, db *DB, scope string) ([]KillSwitch, error) {
	rows, err := db.pool.Query(r.Context(), `SELECT k.scope, k.reason, k.set_by, COALESCE((SELECT p.name FROM person_names p WHERE p.ident = k.set_by), ''), k.set_at, k.set_by_operator
		FROM runtime_kill_switches k WHERE $1 = '' OR k.scope = $1 ORDER BY k.scope`, scope)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (KillSwitch, error) {
		var sc, by, display string
		var st KillSwitchStatus
		var at time.Time
		var byOperator bool
		scanErr := row.Scan(&sc, &st.Reason, &by, &display, &at, &byOperator)
		st.SetByOperator = &byOperator
		k := newKillSwitch(sc)
		team := k.Metadata.Namespace
		if byOperator || sc == "global" || sc == "ci" {
			team = operatorTeamOf(r.Context())
		}
		st.Engaged, st.SetAt, st.SetBy = true, &at, newActor(r.Context(), "User", by, "", display, team)
		k.Status = st
		return k, scanErr
	})
	if err != nil {
		return nil, err
	}
	if scope != "" && len(items) == 0 {
		items = []KillSwitch{newKillSwitch(scope)}
	}
	return items, nil
}

// listKillSwitches returns every active switch. A read error is 503, never an
// empty list: the UI must not show "off" for a switch it could not read.
func listKillSwitches(w http.ResponseWriter, r *http.Request, _ caller, db *DB) error {
	items, err := readKillSwitches(r, db, "")
	if err != nil {
		return err
	}
	return writePage(w, r, "KillSwitchList", items, func(k KillSwitch) serverCursor { return metaKey(k.Metadata) })
}
