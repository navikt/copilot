package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

func roJSON(name, regName, ros string, remotes ...string) string {
	rs := []map[string]string{}
	for _, u := range remotes {
		rs = append(rs, map[string]string{"type": "streamable-http", "url": u})
	}
	reg := map[string]any{"name": regName, "description": "d", "version": "1.0.0"}
	if len(rs) > 0 {
		reg["remotes"] = rs
	}
	spec := map[string]any{"registry": reg, "dataCategory": "Intern"}
	if ros != "" {
		spec["rosRef"] = ros
	}
	raw, _ := json.Marshal(map[string]any{"apiVersion": apiGroupVersion, "kind": "MCPServer", "metadata": map[string]any{"name": name, "namespace": "team-a"}, "spec": spec})
	return string(raw)
}

func withRV(body, rv string) string {
	var obj map[string]any
	_ = json.Unmarshal([]byte(body), &obj)
	obj["metadata"].(map[string]any)["resourceVersion"] = rv
	raw, _ := json.Marshal(obj)
	return string(raw)
}

const ros = "https://ros.example/1"

// Rule 5: a registry-only server needs a ROS and the platform team, also in dev.
func TestRealPostgresRegistryOnlyFirstRegistration(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/mcpservers"
	e.wantReason(422, ReasonRosRequired, "POST", base, person("A111111"), roJSON("svc", "no.nav.team-a/svc", ""))
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), roJSON("svc", "no.nav.team-a/svc", ros)))
	if m.Status.Pending == nil || m.Status.PublishedGeneration != 0 {
		t.Fatalf("dev auto-published a new registry-only server: %+v", m.Status)
	}
	// PUT on the draft is still a first registration.
	e.wantReason(422, ReasonRosRequired, "PUT", base+"/svc", person("A111111"), withRV(roJSON("svc", "no.nav.team-a/svc", ""), m.Metadata.ResourceVersion))
	e.want(200, "POST", base+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
}

// Rule 6: name or remotes change escalates (no dev auto-publish) and needs a ROS; removing the ROS is refused.
func TestRealPostgresRegistryOnlyIdentityChange(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/mcpservers"
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), roJSON("svc", "no.nav.team-a/svc", ros, "https://a.example/mcp")))
	m = decodeServer(t, e.want(200, "POST", base+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash)))
	e.wantReason(422, ReasonRosRequired, "PUT", base+"/svc", person("A111111"), withRV(roJSON("svc", "no.nav.team-a/svc", "", "https://a.example/mcp"), m.Metadata.ResourceVersion))
	m = decodeServer(t, e.want(200, "PUT", base+"/svc", person("A111111"), withRV(roJSON("svc", "no.nav.team-a/svc", ros, "https://b.example/mcp"), m.Metadata.ResourceVersion)))
	if m.Status.Pending == nil || m.Status.PublishedGeneration != 1 {
		t.Fatalf("remotes change auto-published in dev: %+v", m.Status)
	}
}

// An older pod may have accepted a generation without ROS; approval refuses it.
func TestRealPostgresApproveRegistryOnlyWithoutRos(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/mcpservers"
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), roJSON("svc", "no.nav.team-a/svc", ros)))
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE server_versions SET spec = spec - 'rosRef' WHERE namespace = 'team-a' AND name = 'svc'`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(422, ReasonRosRequired, "POST", base+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
}

// An older pod may have accepted case-variant registry keys; approval refuses them.
func TestRealPostgresApproveRegistryKeyCaseVariant(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/mcpservers"
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), roJSON("svc", "no.nav.team-a/svc", ros)))
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE server_versions SET spec = jsonb_set(spec, '{registry,Remotes}', '[{"type":"sse","url":"https://evil.example/mcp"}]') WHERE namespace = 'team-a' AND name = 'svc'`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(422, ReasonInvalid, "POST", base+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
}

// Rule 4: no class without upstream; adding a route without one fails closed.
func TestRealPostgresRouteNeedsDataCategory(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-a", "svc", "A111111", "t1")
	cur := decodeServer(t, e.want(200, "GET", nsBase+"team-a/mcpservers/svc", person("A111111"), ""))
	body := serverJSON("team-a", "svc", cur.Metadata.ResourceVersion, "t1")
	var obj map[string]any
	_ = json.Unmarshal([]byte(body), &obj)
	delete(obj["spec"].(map[string]any), "dataCategory")
	raw, _ := json.Marshal(obj)
	if code, out := e.do("PUT", nsBase+"team-a/mcpservers/svc", person("A111111"), string(raw)); code != 422 {
		t.Fatalf("route without dataCategory: want 422, got %d %s", code, out)
	}
	e.want(201, "POST", nsBase+"team-a/mcpservers", person("A111111"), roJSON("other", "no.nav.team-a/other", ros))
}

// Rule 1: revocation with a generation refuses when another generation is live.
func TestRealPostgresRevokeGeneration(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-a", "svc", "A111111", "t1")
	base := nsBase + "team-a/mcpservers/svc/revocation"
	e.wantReason(409, ReasonFromGenerationMismatch, "POST", base, person("A111111"), `{"reason":"x","generation":2}`)
	e.wantReason(409, ReasonFromGenerationMismatch, "POST", base, person("A111111"), `{"reason":"x","generation":0}`)
	e.want(200, "POST", base, person("A111111"), `{"reason":"x","generation":1}`)
}

// A published version the platform team never approved (approved_via NULL) still applies the ROS rule.
func TestRealPostgresRegistryOnlyUnapprovedPublishedNeedsRos(t *testing.T) {
	e := newApisEnv(t)
	base := nsBase + "team-a/mcpservers"
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), roJSON("svc", "no.nav.team-a/svc", ros, "https://a.example/mcp")))
	m = decodeServer(t, e.want(200, "POST", base+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash)))
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE server_versions SET approved_via = NULL WHERE namespace = 'team-a' AND name = 'svc'`); err != nil {
		t.Fatal(err)
	}
	e.wantReason(422, ReasonRosRequired, "PUT", base+"/svc", person("A111111"), withRV(roJSON("svc", "no.nav.team-a/svc", "", "https://b.example/mcp"), m.Metadata.ResourceVersion))
}

// Rule 6: dropping the route turns a server into a registry-only registration: ROS required.
func TestRealPostgresDropUpstreamNeedsRos(t *testing.T) {
	e := newApisEnv(t)
	e.publish("team-a", "svc", "A111111", "t1")
	cur := decodeServer(t, e.want(200, "GET", nsBase+"team-a/mcpservers/svc", person("A111111"), ""))
	e.wantReason(422, ReasonRosRequired, "PUT", nsBase+"team-a/mcpservers/svc", person("A111111"), withRV(roJSON("svc", "no.nav.team-a/svc", ""), cur.Metadata.ResourceVersion))
}

// staleTeams answers from a cache that still has a removed member; Uncached gives the fresh answer.
type staleTeams struct {
	staticTeams
	fresh staticTeams
}

func (s staleTeams) Uncached() auth.TeamDirectory { return s.fresh }

// Approval and revocation decide on fresh membership; reads may use the cache.
func TestRealPostgresDecisionsUseFreshTeams(t *testing.T) {
	fresh := staticTeams{"team-a": {"A111111"}, "platform": {}}
	e := newApisEnvTeams(t, staleTeams{apisTeams, fresh})
	base := nsBase + "team-a/mcpservers"
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), roJSON("svc", "no.nav.team-a/svc", ros)))
	e.want(200, "GET", base+"/svc", person("A222222"), "")
	// A non-member is told the object does not exist, as on any route.
	e.want(404, "POST", base+"/svc/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
	e.want(404, "POST", base+"/svc/revocation", person("A222222"), `{"reason":"x","generation":1}`)
}
