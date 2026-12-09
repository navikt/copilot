package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// slackBodies is a webhook that records every body it is sent.
func slackBodies(t *testing.T) (*slackNotifier, func() []string) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		bodies = append(bodies, string(raw))
	}))
	t.Cleanup(srv.Close)
	return newSlackNotifier(srv.URL), func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), bodies...) }
}

// A grant on another team's server revoked by that team: both teams get a
// notice, and the server's team an event in its server's history.
func TestRealPostgresGrantRevokedNotifiesBothTeams(t *testing.T) {
	e := newApisEnv(t)
	e.publish("aksel-studio", "egen", "A555555", "les")
	e.publish("team-b", "kodeverk", "B444444", "lookup")
	base := nsBase + "aksel-studio/agentprofiles/"
	q := decodeProfile(t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"),
		profileJSON("aksel-studio", "mixed", "", "aksel-studio/egen=les", "team-b/kodeverk=lookup")))
	var cross string
	for _, g := range q.Status.Grants {
		if g.ServerRef.Namespace == "team-b" {
			cross = g.ContentHash
		}
	}
	// B444444 is in both teams from here.
	apisTeams["aksel-studio"] = append(apisTeams["aksel-studio"], "B444444")
	t.Cleanup(func() { apisTeams["aksel-studio"] = apisTeams["aksel-studio"][:len(apisTeams["aksel-studio"])-1] })
	e.want(200, "POST", base+"mixed/approval", person("B444444"), grantBody(1, "team-b/kodeverk", cross))
	e.exec(`UPDATE notice_outbox SET delivered_at = now()`)
	// A grantor in both teams: the grant still shows in the server's history.
	if h := e.want(200, "GET", nsBase+"team-b/mcpservers/kodeverk/history", person("B444444"), ""); !strings.Contains(h, `"agent_profile_access_granted"`) {
		t.Fatalf("server history lacks the grant: %s", h)
	}
	// In both teams, the revoker still acts as the server's owner team.

	e.want(200, "POST", base+"mixed/revocation", person("B444444"), `{"reason":"x","serverRef":{"group":"fleet.nav.no","kind":"MCPServer","namespace":"team-b","name":"kodeverk"}}`)
	if n := e.count(`SELECT count(*) FROM notice_outbox WHERE delivered_at IS NULL AND change = 'access-revoked' AND role = 'owner' AND generation = 1
		AND kind = 'AgentProfile' AND namespace = 'aksel-studio' AND name = 'mixed' AND COALESCE(team, namespace) IN ('aksel-studio', 'team-b')`); n != 2 {
		t.Fatalf("want one notice per team, got %d", n)
	}
	if n := e.count(`SELECT count(*) FROM notice_outbox WHERE delivered_at IS NULL AND COALESCE(team, namespace) = 'team-b'`); n != 1 {
		t.Fatalf("the server's team got %d notices", n)
	}
	if h := e.want(200, "GET", nsBase+"team-b/mcpservers/kodeverk/history", person("B444444"), ""); !strings.Contains(h, `"agent_profile_access_revoked"`) {
		t.Fatalf("server history lacks the revoke: %s", h)
	}
	n, bodies := slackBodies(t)
	if sent, err := deliverNotices(context.Background(), e.db, n); err != nil || sent != 2 {
		t.Fatalf("delivery: sent=%d err=%v", sent, err)
	}
	got := strings.Join(bodies(), "\n")
	for _, team := range []string{"team aksel-studio", "team team-b"} {
		if !strings.Contains(got, "aksel-studio/mixed, generasjon 1, "+team+", MCP-server team-b/kodeverk") {
			t.Fatalf("no notice to %s: %s", team, got)
		}
	}
	for _, p := range []string{"B444444", "A111111", testOid("B444444")} {
		if strings.Contains(got, p) {
			t.Fatalf("the Slack line names a person (%s): %s", p, got)
		}
	}
}

// A grant on the team's own server revoked: one notice, to that team.
func TestRealPostgresOwnGrantRevokedNotifiesOnce(t *testing.T) {
	e := newApisEnv(t)
	e.publish("aksel-studio", "egen", "A555555", "les")
	e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", "own", "", "aksel-studio/egen=les"))
	e.want(200, "POST", nsBase+"aksel-studio/agentprofiles/own/revocation", person("A111111"), `{"reason":"x","serverRef":{"group":"fleet.nav.no","kind":"MCPServer","namespace":"aksel-studio","name":"egen"}}`)
	if got := e.outbox(); len(got) != 2 || got[1] != "AgentProfile aksel-studio/own 1 access-revoked team-self" {
		t.Fatalf("outbox: %q", got)
	}
}

// Design 5b: a raised quota is widening and the notice says so; a lower one is not.
func TestRealPostgresProfileQuotaRaiseIsWidening(t *testing.T) {
	e := newApisEnv(t)
	e.publish("aksel-studio", "egen", "A555555", "les")
	url := nsBase + "aksel-studio/agentprofiles"
	p := decodeProfile(t, e.want(201, "POST", url, person("A111111"), profileJSON("aksel-studio", "own", "", "aksel-studio/egen=les")))
	up := strings.Replace(profileJSON("aksel-studio", "own", p.Metadata.ResourceVersion, "aksel-studio/egen=les"), `"dailyCalls":2000`, `"dailyCalls":3000`, 1)
	p = decodeProfile(t, e.want(200, "PUT", url+"/own", person("A111111"), up))
	down := strings.Replace(profileJSON("aksel-studio", "own", p.Metadata.ResourceVersion, "aksel-studio/egen=les"), `"dailyCalls":2000`, `"dailyCalls":1000`, 1)
	e.want(200, "PUT", url+"/own", person("A111111"), down)
	got := e.outbox()
	if len(got) != 3 || got[1] != "AgentProfile aksel-studio/own 2 widened team-self" || got[2] != "AgentProfile aksel-studio/own 3 published team-self" {
		t.Fatalf("outbox: %q", got)
	}
}

// A row inserted already published would skip the publish guards (G3, G6).
func TestRealPostgresPublishNotOnInsert(t *testing.T) {
	e := newApisEnv(t)
	for _, table := range []string{"workload_binding_resources", "agent_profile_resources"} {
		_, err := e.db.pool.Exec(context.Background(), `INSERT INTO `+table+` (namespace, name, published_generation) VALUES ('aksel-studio', 'direct', 1)`)
		if err == nil || !strings.Contains(err.Error(), "inserted unpublished") {
			t.Fatalf("%s: an insert with published_generation must be refused, got %v", table, err)
		}
	}
	e.exec(`INSERT INTO agent_profile_resources (namespace, name) VALUES ('aksel-studio', 'draft')`)
}

// A resource name that holds a NAVident or an oid is never sent to Slack (#3816).
func TestTeamNoticeHidesIdentInName(t *testing.T) {
	line := teamNotice("team-a123456", "team-a123456/a123456-mcp", "AgentProfile", "team-a123456", "kari-A123456", 2, "access-revoked", "owner")
	if strings.Contains(strings.ToLower(line), "a123456") || !strings.Contains(line, "(navn skjult)") {
		t.Fatalf("Slack line names a person: %s", line)
	}
	if line := teamNotice("team-a", "", "AgentProfile", "team-a", "p-"+testOid("A111111"), 1, "published", "team-self"); strings.Contains(line, testOid("A111111")) {
		t.Fatalf("Slack line holds an oid: %s", line)
	}
}

// After a full revoke the new generation is measured against the revoked one: a higher quota is widening.
func TestRealPostgresQuotaRaiseAfterRevokeIsWidening(t *testing.T) {
	e := newApisEnv(t)
	e.publish("aksel-studio", "egen", "A555555", "les")
	url := nsBase + "aksel-studio/agentprofiles"
	e.want(201, "POST", url, person("A111111"), profileJSON("aksel-studio", "own", "", "aksel-studio/egen=les"))
	p := decodeProfile(t, e.want(200, "POST", url+"/own/revocation", person("A111111"), `{"reason":"x"}`))
	up := strings.Replace(profileJSON("aksel-studio", "own", p.Metadata.ResourceVersion, "aksel-studio/egen=les"), `"dailyCalls":2000`, `"dailyCalls":3000`, 1)
	e.want(200, "PUT", url+"/own", person("A111111"), up)
	got := e.outbox()
	if len(got) != 3 || got[2] != "AgentProfile aksel-studio/own 2 widened team-self" {
		t.Fatalf("outbox: %q", got)
	}
}
