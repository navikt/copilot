package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

const (
	apiSmokeID  = "abcd0000-0000-4000-8000-00000000abcd"
	apiSmokeOid = "0f0f0f0f-0000-4000-8000-000000000f0f"
)

func smokeTok(azp, oid string) string {
	return `claims:{"idtyp":"app","azp":"` + azp + `","oid":"` + oid + `"}`
}

func smokeServer(smokeID string) *server {
	s := newServer()
	s.cluster = "dev-gcp"
	s.operatorTeam = "platform"
	s.operatorGroup = operatorGroupID
	s.smokeClientID = smokeID
	return s
}

// The smoke reaches only listed routes in smoke-fleet. Without a database a request that passes ends in 503.
func TestSmokeTeamScope(t *testing.T) {
	h := smokeServer(apiSmokeID).routes(testAuthz(t), adminID, apisTeams, nil)
	tok := smokeTok(apiSmokeID, apiSmokeOid)
	n, o := nsBase+smokeTeam+"/", nsBase+"team-a/"
	type req struct{ method, path string }
	for _, r := range []req{
		{"GET", apisPrefix + "/whoami"}, {"GET", apisPrefix + "/"},
		{"GET", n + "mcpservers"}, {"POST", n + "mcpservers"}, {"PUT", n + "mcpservers/svc"},
		{"POST", n + "mcpservers/svc/revocation"},
		{"GET", n + "agentprofiles"}, {"POST", n + "agentprofiles"}, {"POST", n + "agentprofiles/p/approval"},
		{"GET", n + "killswitches/team"}, {"POST", n + "killswitches/team/engage"}, {"POST", n + "killswitches/team/release"},
	} {
		if c := do(t, h, r.method, r.path, tok, "{}").Code; c != http.StatusServiceUnavailable {
			t.Errorf("%s %s: %d, want through (503)", r.method, r.path, c)
		}
	}
	for _, r := range []req{
		// Another team.
		{"GET", o + "mcpservers"}, {"POST", o + "mcpservers"}, {"POST", o + "agentprofiles"},
		{"POST", o + "killswitches/team/engage"}, {"GET", o + "killswitches/team"},
		// Operations without a team.
		{"GET", apisPrefix + "/mcpservers"}, {"GET", apisPrefix + "/agentprofiles"}, {"GET", apisPrefix + "/mcpservercatalogentries"},
		// Global and ci act cluster-wide.
		{"POST", apisPrefix + "/killswitches/global/engage"}, {"POST", apisPrefix + "/killswitches/ci/engage"},
		{"GET", apisPrefix + "/killswitches"}, {"GET", apisPrefix + "/runtimebindings"},
		// Routes in smoke-fleet the smoke does not list: approval of MCP servers is the operator's (F181).
		{"POST", n + "mcpservers/svc/approval"}, {"POST", n + "mcpservers/svc/rollback"},
		{"GET", n + "agentsessions"}, {"POST", n + "repositorybindings"}, {"POST", n + "workloadbindings"},
		{"GET", n + "apps"}, {"POST", n + "agentprofiles/p/operatorapproval"},
	} {
		if c := do(t, h, r.method, r.path, tok, "{}").Code; c != http.StatusForbidden {
			t.Errorf("%s %s: %d, want 403", r.method, r.path, c)
		}
	}
}

// Every mounted route that is not in smokeRoutes refuses the smoke: a new route stays closed until listed.
func TestSmokeNewRouteClosed(t *testing.T) {
	h := smokeServer(apiSmokeID).routes(testAuthz(t), adminID, apisTeams, nil)
	tok := smokeTok(apiSmokeID, apiSmokeOid)
	for pattern, allowed := range routeTable {
		if smokeRoutes[pattern] || allowed[0] == callerFleetCI {
			continue
		}
		person := allowed[0] == callerPerson || allowed[0] == callerPersonDelegated
		if !person && allowed[0] != callerOperatorGroup {
			continue // app routes: the smoke's azp is no caller there
		}
		method, path := tablePath(pattern)
		path = strings.Replace(path, "/namespaces/team-a/", "/namespaces/"+smokeTeam+"/", 1)
		if c := do(t, h, method, path, tok, "{}").Code; c != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", pattern, c)
		}
	}
}

// A person token from the smoke client never becomes the smoke, and the smoke off admits nobody.
func TestSmokeNeverPerson(t *testing.T) {
	h := smokeServer(apiSmokeID).routes(testAuthz(t), adminID, apisTeams, nil)
	for name, tok := range map[string]string{
		"person, no idtyp":   "user:" + apiSmokeID + ":A111111",
		"person, idtyp user": `claims:{"idtyp":"user","azp":"` + apiSmokeID + `","oid":"` + apiSmokeOid + `","NAVident":"A111111","tid":"` + testTenant + `"}`,
		"other app":          smokeTok(gatewayID, apiSmokeOid),
		"no oid":             smokeTok(apiSmokeID, ""),
	} {
		for _, p := range []string{nsBase + smokeTeam + "/mcpservers", nsBase + smokeTeam + "/killswitches/team"} {
			if c := do(t, h, "GET", p, tok, "").Code; c != http.StatusUnauthorized {
				t.Errorf("%s on %s: %d, want 401", name, p, c)
			}
		}
	}
}

// A person's token through the smoke client is refused on delegated routes too, where any ordering app passes Orderer.
func TestSmokeClientPersonDelegated(t *testing.T) {
	h := smokeServer(apiSmokeID).routes(testAuthz(t), adminID, apisTeams, nil)
	if c := do(t, h, "GET", nsBase+smokeTeam+"/agentsessions", "user:"+apiSmokeID+":A111111", "").Code; c != http.StatusForbidden {
		t.Errorf("person via smoke client: %d, want 403", c)
	}
}

// New refuses a smoke client that is also a runtime worker: it would claim runs outside smoke-fleet.
func TestSmokeNotRuntimeClient(t *testing.T) {
	t.Setenv("FLEET_RUNTIME_CLIENT_IDS", apiSmokeID+"=team-a")
	_, err := New(Config{Authz: testAuthz(t), Teams: apisTeams, AdminClientID: adminID, OperatorTeam: "copilot", Cluster: "dev-gcp", SmokeClientID: apiSmokeID})
	if err == nil || !strings.Contains(err.Error(), "FLEET_RUNTIME_CLIENT_IDS") {
		t.Fatalf("New: %v, want the runtime overlap refused", err)
	}
}

// Prod config: New refuses the smoke client outside dev-gcp, and without it the smoke token is 401.
func TestSmokeRejectedInProdConfig(t *testing.T) {
	a := testAuthz(t)
	for _, cfg := range []Config{
		{Authz: a, Teams: apisTeams, AdminClientID: adminID, OperatorTeam: "copilot", Cluster: "prod-gcp", SmokeClientID: apiSmokeID},
		{Authz: a, Teams: apisTeams, AdminClientID: adminID, OperatorTeam: "copilot", Cluster: "dev-gcp", SmokeClientID: gatewayID},
		{Authz: a, Teams: apisTeams, AdminClientID: adminID, OperatorTeam: "copilot", Cluster: "dev-gcp", SmokeClientID: adminID},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("New accepted smoke client %s in %s", cfg.SmokeClientID, cfg.Cluster)
		}
	}
	s := smokeServer("")
	s.cluster = "prod-gcp"
	h := s.routes(a, adminID, apisTeams, nil)
	tok := smokeTok(apiSmokeID, apiSmokeOid)
	for _, p := range []string{apisPrefix + "/whoami", nsBase + smokeTeam + "/mcpservers", nsBase + smokeTeam + "/killswitches/team"} {
		if c := do(t, h, "GET", p, tok, "").Code; c != http.StatusUnauthorized {
			t.Errorf("prod %s: %d, want 401", p, c)
		}
	}
}

// Pause, a 403 and a refused global switch each leave an Application audit row with the real oid and azp.
func TestRealPostgresSmokeAudit(t *testing.T) {
	db := openTestDB(t)
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := smokeServer(apiSmokeID)
	s.store.Store(&storeBox{db})
	h := s.routes(testAuthz(t), adminID, apisTeams, nil)
	tok := smokeTok(apiSmokeID, apiSmokeOid)
	n := nsBase + smokeTeam + "/killswitches/team/"
	for _, p := range []string{n + "engage", n + "release"} {
		if rec := do(t, h, "POST", p, tok, `{"reason":"smoke"}`); rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", p, rec.Code, rec.Body)
		}
	}
	if c := do(t, h, "GET", nsBase+"team-a/mcpservers", tok, "").Code; c != http.StatusForbidden {
		t.Fatalf("other team: %d", c)
	}
	if c := do(t, h, "POST", apisPrefix+"/killswitches/global/engage", tok, `{"reason":"x"}`).Code; c != http.StatusForbidden {
		t.Fatalf("global: %d", c)
	}
	rows, err := db.pool.Query(context.Background(), `SELECT action, actor, actor_kind, actor_oid::text, actor_client_id FROM audit_events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var action, actor, kind, oid, client string
		if err := rows.Scan(&action, &actor, &kind, &oid, &client); err != nil {
			t.Fatal(err)
		}
		if actor != smokeIdent || kind != "Application" || oid != apiSmokeOid || client != apiSmokeID {
			t.Errorf("%s: actor %q kind %q oid %q client %q", action, actor, kind, oid, client)
		}
		actions = append(actions, action)
	}
	want := []string{"kill_switch", "kill_switch", "smoke_forbidden", "smoke_forbidden"}
	if len(actions) != len(want) {
		t.Fatalf("audit actions %v, want %v", actions, want)
	}
	for i := range want {
		if actions[i] != want[i] {
			t.Fatalf("audit actions %v, want %v", actions, want)
		}
	}
}

// The smoke's MCP submissions are an Application's: never approvable as a person's, and classified like CI,
// so a registry title change does not auto-publish.
func TestRealPostgresSmokeSubmitIsApplication(t *testing.T) {
	e := newApisEnv(t)
	e.srv.smokeClientID = apiSmokeID
	tok := smokeTok(apiSmokeID, apiSmokeOid)
	base := nsBase + smokeTeam + "/mcpservers"
	m := decodeServer(t, e.want(201, "POST", base, tok, registryServerJSON(smokeTeam, "svc", "no.nav."+smokeTeam+"/svc")))
	var kind string
	if err := e.db.pool.QueryRow(context.Background(), `SELECT submitted_by_kind FROM server_versions WHERE namespace = $1 AND name = 'svc'`, smokeTeam).Scan(&kind); err != nil || kind != "Application" {
		t.Fatalf("submitted_by_kind %q %v, want Application", kind, err)
	}
	e.wantReason(403, ReasonSubmitterNotPerson, "POST", base+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))

	// A person in the team resubmitting the same spec gets a User generation that the platform team may approve.
	apisTeams[smokeTeam] = []string{"B555555"}
	t.Cleanup(func() { delete(apisTeams, smokeTeam) })
	cur0 := decodeServer(t, e.want(200, "GET", base+"/svc", person("B555555"), ""))
	var b0 map[string]any
	_ = json.Unmarshal([]byte(registryServerJSON(smokeTeam, "svc", "no.nav."+smokeTeam+"/svc")), &b0)
	b0["metadata"].(map[string]any)["resourceVersion"] = cur0.Metadata.ResourceVersion
	raw0, _ := json.Marshal(b0)
	re := decodeServer(t, e.want(200, "PUT", base+"/svc", person("B555555"), string(raw0)))
	if re.Status.Pending == nil || re.Status.Pending.Generation != 2 {
		t.Fatalf("person resubmit: pending %+v, want a new generation 2", re.Status.Pending)
	}
	e.want(200, "POST", base+"/svc/approval", person("P999999"), approval(2, re.Status.Pending.ContentHash))

	cur := decodeServer(t, e.want(200, "GET", base+"/svc", tok, ""))
	var body map[string]any
	_ = json.Unmarshal([]byte(registryServerJSON(smokeTeam, "svc", "no.nav."+smokeTeam+"/svc")), &body)
	body["metadata"].(map[string]any)["resourceVersion"] = cur.Metadata.ResourceVersion
	body["spec"].(map[string]any)["registry"].(map[string]any)["title"] = "new"
	raw, _ := json.Marshal(body)
	got := decodeServer(t, e.want(200, "PUT", base+"/svc", tok, string(raw)))
	if got.Status.PublishedGeneration != 2 || got.Status.Pending == nil {
		t.Fatalf("smoke title change: published %d pending %v, want it to wait for approval", got.Status.PublishedGeneration, got.Status.Pending)
	}
}

// Consent is a person's: an Application caller never grants, even in the server's owner team.
func TestRealPostgresSmokeNeverGrants(t *testing.T) {
	e := newApisEnv(t)
	_, _, gen2 := publishProfileWithPending(e)
	var hash string
	for _, g := range gen2.Status.Grants {
		if g.ServerRef.Namespace == "team-b" {
			hash = g.ContentHash
		}
	}
	c := caller{Kind: "Application", Ident: smokeIdent, Oid: apiSmokeOid, Azp: apiSmokeID, Teams: []string{"team-b"}}
	ref := TypedRef{Group: "fleet.nav.no", Kind: "MCPServer", Namespace: "team-b", Name: "kodeverk"}
	err := e.db.grantProfile(context.Background(), c, "aksel-studio", "assistant", 2, ref, hash)
	var se *statusError
	if !errors.As(err, &se) || se.code != http.StatusForbidden {
		t.Fatalf("smoke grant: %v, want 403", err)
	}
}

func TestRealPostgresSmokeProfileResubmitByPerson(t *testing.T) {
	e := newApisEnv(t)
	e.srv.smokeClientID = apiSmokeID
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	base := nsBase + smokeTeam + "/agentprofiles"
	spec := func(rv string) string { return profileJSON(smokeTeam, "p", rv, "team-b/kodeverk=lookup") }
	p := decodeProfile(t, e.want(201, "POST", base, smokeTok(apiSmokeID, apiSmokeOid), spec("")))
	if p.Status.Pending == nil || p.Status.Pending.Generation != 1 {
		t.Fatalf("smoke draft: pending %+v, want generation 1", p.Status.Pending)
	}

	// A person in the team resubmitting the same spec gets a generation of their own.
	apisTeams[smokeTeam] = []string{"B555555"}
	t.Cleanup(func() { delete(apisTeams, smokeTeam) })
	re := decodeProfile(t, e.want(200, "PUT", base+"/p", person("B555555"), spec(p.Metadata.ResourceVersion)))
	if re.Status.Pending == nil || re.Status.Pending.Generation != 2 || re.Status.Pending.SubmittedBy == nil || re.Status.Pending.SubmittedBy.Kind != "User" {
		t.Fatalf("person resubmit: pending %+v, want a User generation 2", re.Status.Pending)
	}
}
