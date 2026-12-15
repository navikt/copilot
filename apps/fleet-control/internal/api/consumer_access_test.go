package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/navikt/copilot/fleet-control/internal/canon"
	"github.com/navikt/copilot/fleet-control/internal/model"
)

// F183 (forbrukernivå, option B). Numbers refer to the design's test plan.

// accessJSON is serverJSON with extra spec fields.
func accessJSON(ns, name, rv string, extra map[string]any, tools ...string) string {
	var m map[string]any
	_ = json.Unmarshal([]byte(serverJSON(ns, name, rv, tools...)), &m)
	spec := m["spec"].(map[string]any)
	for k, v := range extra {
		spec[k] = v
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

// publishAccess creates team-b/name with extra and has the platform team approve it.
func (e *apisEnv) publishAccess(name string, extra map[string]any, tools ...string) {
	e.t.Helper()
	m := decodeServer(e.t, e.want(201, "POST", nsBase+"team-b/mcpservers", person("B444444"), accessJSON("team-b", name, "", extra, tools...)))
	e.want(200, "POST", nsBase+"team-b/mcpservers/"+name+"/approval", person("P999999"), approval(1, m.Status.Pending.ContentHash))
}

// putAccess submits a new team-b/name spec as B444444 and returns the server.
func (e *apisEnv) putAccess(name string, extra map[string]any, tools ...string) MCPServer {
	e.t.Helper()
	cur := decodeServer(e.t, e.want(200, "GET", nsBase+"team-b/mcpservers/"+name, person("B444444"), ""))
	return decodeServer(e.t, e.want(200, "PUT", nsBase+"team-b/mcpservers/"+name, person("B444444"), accessJSON("team-b", name, cur.Metadata.ResourceVersion, extra, tools...)))
}

// grantOf returns the profile's grant on team-b/kodeverk, read by the profile's team.
func (e *apisEnv) grantOf(profile string) (AgentProfileV1, GrantStatus) {
	e.t.Helper()
	p := decodeProfile(e.t, e.want(200, "GET", nsBase+"aksel-studio/agentprofiles/"+profile, person("A111111"), ""))
	for _, g := range p.Status.Grants {
		if g.ServerRef.key() == "team-b/kodeverk" {
			return p, g
		}
	}
	e.t.Fatalf("%s has no grant on team-b/kodeverk: %+v", profile, p.Status)
	return p, GrantStatus{}
}

func (e *apisEnv) auditCount(action string) int {
	e.t.Helper()
	var n int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_events WHERE action = $1`, action).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func submitStudio(e *apisEnv, name string, grants ...string) AgentProfileV1 {
	e.t.Helper()
	return decodeProfile(e.t, e.want(201, "POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", name, "", grants...)))
}

var readRisk = map[string]any{"toolRisk": map[string]string{"lookup": "read"}}

func withAccess(level string, m map[string]any) map[string]any {
	out := map[string]any{"consumerAccess": level}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// 1, 25 and the positive case: missing level waits; ApproveWrites gives Level
// only when every tool asked for is read; Open gives Level for all.
func TestRealPostgresConsumerAccessLevelGrant(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", map[string]any{"toolRisk": map[string]string{"lookup": "read", "write": "write"}, "rosRef": "https://ros/1", "consumerAccess": accessApproveWrites}, "lookup", "write")
	e.publishAccess("legacy", nil, "lookup")

	// Other teams see the level in the catalogue; an unset one as ApproveAll.
	for name, want := range map[string]string{"kodeverk": accessApproveWrites, "legacy": accessApproveAll} {
		if c := e.want(200, "GET", nsBase+"team-b/mcpservercatalogentries/"+name, person("A111111"), ""); !strings.Contains(c, `"consumerAccess":"`+want+`"`) {
			t.Errorf("catalog %s consumerAccess, want %s: %s", name, want, c)
		}
	}

	// 1: no consumerAccess is ApproveAll: another team's profile waits.
	p := submitStudio(e, "legacy", "team-b/legacy=lookup")
	if p.Status.PublishedGeneration != 0 || p.Status.Grants[0].Granted {
		t.Fatalf("missing level must wait for the owner team: %+v", p.Status)
	}

	// Read tool only under ApproveWrites: Level, published at once.
	if p, g := func() (AgentProfileV1, GrantStatus) {
		submitStudio(e, "reader", "team-b/kodeverk=lookup")
		return e.grantOf("reader")
	}(); !g.Granted || g.Basis != "Level" || p.Status.PublishedGeneration != 1 {
		t.Fatalf("read tool under ApproveWrites must be granted by level: %+v %+v", g, p.Status)
	}
	// 25: one read and one write tool on the same server: no Level, the whole grant waits.
	submitStudio(e, "mixed", "team-b/kodeverk=lookup,write")
	if p, g := e.grantOf("mixed"); g.Granted || g.Basis != "" || p.Status.PublishedGeneration != 0 {
		t.Fatalf("a write tool beside a read tool must make the whole grant wait: %+v %+v", g, p.Status)
	}
	if n := e.auditCount("grant.granted_by_level"); n != 2 { // profile and server history, reader only
		t.Fatalf("grant.granted_by_level rows: %d, want 2", n)
	}
	// The owner team still grants the waiting one: basis Consent.
	_, g := e.grantOf("mixed")
	e.want(200, "POST", nsBase+"aksel-studio/agentprofiles/mixed/approval", person("B444444"), grantBody(1, "team-b/kodeverk", g.ContentHash))
	if _, g := e.grantOf("mixed"); !g.Granted || g.Basis != "Consent" {
		t.Fatalf("the owner team's grant is Consent: %+v", g)
	}
}

// 16: a profile cannot set the basis of its grant.
func TestRealPostgresConsumerAccessClientCannotSetBasis(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", nil, "lookup")
	body := strings.Replace(profileJSON("aksel-studio", "sneaky", "", "team-b/kodeverk=lookup"), `"maxRisk":"Read"`, `"maxRisk":"Read","basis":"Level"`, 1)
	if code, out := e.do("POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), body); code/100 == 2 {
		t.Fatalf("a grant with basis must be refused, got %d %s", code, out)
	}
}

// 3, 4 (no self-approval), 5, 6, 7, 17, 18, 23: widening waits for team
// copilot and then grants pending profiles by level; narrowing publishes at
// once, revokes Level grants and keeps Consent.
func TestRealPostgresConsumerAccessWidenNarrow(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", readRisk, "lookup")

	// Consent: granted by the owner team while the level is ApproveAll.
	c := submitStudio(e, "consent", "team-b/kodeverk=lookup")
	e.want(200, "POST", nsBase+"aksel-studio/agentprofiles/consent/approval", person("B444444"), grantBody(1, "team-b/kodeverk", c.Status.Grants[0].ContentHash))
	if _, g := e.grantOf("consent"); g.Basis != "Consent" { // 18: the default basis
		t.Fatalf("an owner grant is Consent: %+v", g)
	}
	// Pending before the widening.
	submitStudio(e, "waiting", "team-b/kodeverk=lookup")

	// 3: a looser level waits for team copilot; the old rule holds meanwhile.
	w := e.putAccess("kodeverk", withAccess(accessOpen, readRisk), "lookup")
	if w.Status.Pending == nil || w.Status.PublishedGeneration != 1 {
		t.Fatalf("widening must wait for team copilot: %+v", w.Status)
	}
	submitStudio(e, "early", "team-b/kodeverk=lookup")
	if _, g := e.grantOf("early"); g.Granted {
		t.Fatalf("the old level holds until approval: %+v", g)
	}
	// 4: the owner team cannot approve its own widening.
	e.wantReason(403, ReasonNotPlatformTeam, "POST", nsBase+"team-b/mcpservers/kodeverk/approval", person("B444444"), approval(2, w.Status.Pending.ContentHash))
	e.want(200, "POST", nsBase+"team-b/mcpservers/kodeverk/approval", person("P999999"), approval(2, w.Status.Pending.ContentHash))
	for _, name := range []string{"waiting", "early"} {
		if p, g := e.grantOf(name); !g.Granted || g.Basis != "Level" || p.Status.PublishedGeneration != 1 {
			t.Fatalf("%s: a pending profile the widening covers is granted by level and published: %+v %+v", name, g, p.Status)
		}
	}
	if n := e.auditCount("consumer_access_changed"); n != 1 {
		t.Fatalf("consumer_access_changed after widening: %d", n)
	}
	before := len(e.outbox())

	// 5: narrowing publishes without approval.
	n := e.putAccess("kodeverk", readRisk, "lookup")
	if n.Status.Pending != nil || n.Status.PublishedGeneration != 3 {
		t.Fatalf("narrowing must publish at once: %+v", n.Status)
	}
	// 6: Level grants are revoked; 7: Consent stays.
	for _, name := range []string{"waiting", "early"} {
		if _, g := e.grantOf(name); g.Granted || g.Basis != "Level" || g.Reason != "AccessRevoked" {
			t.Fatalf("%s: narrowing must revoke the Level grant: %+v", name, g)
		}
	}
	if _, g := e.grantOf("consent"); !g.Granted || g.Basis != "Consent" {
		t.Fatalf("narrowing must keep the Consent grant: %+v", g)
	}
	// 17: one consumer_access_changed per change, one row per grant in each history.
	if got := e.auditCount("consumer_access_changed"); got != 2 {
		t.Fatalf("consumer_access_changed: %d, want 2", got)
	}
	if got := e.auditCount("grant.revoked_by_level"); got != 4 {
		t.Fatalf("grant.revoked_by_level rows: %d, want 4 (2 grants x profile and server)", got)
	}
	// 23: one notice per affected consumer team, not per grant.
	if got := e.outbox()[before:]; len(got) != 1 || !strings.HasSuffix(got[0], "access-revoked owner") {
		t.Fatalf("narrowing notices: %q", got)
	}
}

// 20: a rollback to a looser level is refused; it is a new generation for team copilot.
func TestRealPostgresConsumerAccessRollbackWidens(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", withAccess(accessOpen, readRisk), "lookup")
	e.putAccess("kodeverk", readRisk, "lookup")
	e.wantReason(409, ReasonRollbackTargetNotApproved, "POST", nsBase+"team-b/mcpservers/kodeverk/rollback", person("B444444"), `{"fromGeneration":2,"toGeneration":1,"reason":"oops"}`)
}

// 13: a profile submission locks the server row before reading its level, so
// a narrowing that commits while the submission waits is the level it reads.
func TestRealPostgresConsumerAccessSubmitWaitsForNarrowing(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", withAccess(accessOpen, readRisk), "lookup")
	ctx := context.Background()
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM servers WHERE namespace = 'team-b' AND name = 'kodeverk' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = e.do("POST", nsBase+"aksel-studio/agentprofiles", person("A111111"), profileJSON("aksel-studio", "racer", "", "team-b/kodeverk=lookup"))
	}()
	// Wait until the submission blocks on the server row.
	for i := 0; ; i++ {
		var waiting bool
		if err := e.db.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE '%FROM servers%FOR SHARE%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if i > 200 {
			t.Fatal("the submission never waited on the server row")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Narrow in the same row-locked transaction: the published spec loses Open.
	if _, err := tx.Exec(ctx, `UPDATE server_versions SET spec = spec - 'consumerAccess' WHERE namespace = 'team-b' AND name = 'kodeverk'`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	if _, g := e.grantOf("racer"); g.Granted {
		t.Fatalf("a submission that waited for a narrowing must not get a Level grant: %+v", g)
	}
}

// 2, 21, 22, 27: validation of the field.
func TestConsumerAccessValidation(t *testing.T) {
	base := MCPServerSpec{DataCategory: "Intern", Upstream: &Upstream{App: "svc", URL: "http://svc.team-b/mcp"}, AllowedTools: []string{"lookup"}, ToolRisk: map[string]string{"lookup": "read"}}
	for _, c := range []struct {
		name, level, dc string
		ok              bool
	}{
		{"unknown value is refused, not defaulted (2)", "Approve", "Intern", false},
		{"lower case is unknown (2)", "open", "Intern", false},
		{"Open on Fortrolig (21)", accessOpen, "Fortrolig", false},
		{"raising dataCategory on an Open server (22)", accessOpen, "Fortrolig", false},
		{"ApproveWrites on Fortrolig", accessApproveWrites, "Fortrolig", true},
		{"Open on Intern", accessOpen, "Intern", true},
	} {
		s := base
		s.ConsumerAccess, s.DataCategory = c.level, c.dc
		_, _, err := validateServerSpec("dev-gcp", "platform", "team-b", "kodeverk", s, false)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
	// 27: explicit ApproveAll hashes as the missing field.
	explicit := base
	explicit.ConsumerAccess = accessApproveAll
	a, _, err := validateServerSpec("dev-gcp", "platform", "team-b", "kodeverk", explicit, false)
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := validateServerSpec("dev-gcp", "platform", "team-b", "kodeverk", base, false)
	ha, _ := canon.Hashes(a)
	hb, _ := canon.Hashes(b)
	if ha[0] != hb[0] {
		t.Fatalf("explicit ApproveAll must hash as missing: %s != %s", ha[0], hb[0])
	}
}

// 8, 9, 10, 25 at the unit level: what ApproveWrites and Open cover.
func TestLevelCovers(t *testing.T) {
	srv := func(level, dc, def string, risk map[string]string) MCPServerSpec {
		return MCPServerSpec{ConsumerAccess: level, DataCategory: dc, AllowedTools: []string{"a", "b"}, ToolRisk: risk, DefaultRisk: def,
			Registry: json.RawMessage(`{"tools":[{"name":"b","annotations":{"readOnlyHint":true}}]}`)}
	}
	for _, c := range []struct {
		name  string
		spec  MCPServerSpec
		tools []string
		want  bool
	}{
		{"ApproveAll never", srv("", "Intern", "read", nil), []string{"a"}, false},
		{"ApproveWrites, read tool", srv(accessApproveWrites, "Intern", "", map[string]string{"a": "read"}), []string{"a"}, true},
		{"25: read and write tool", srv(accessApproveWrites, "Intern", "", map[string]string{"a": "read", "b": "write"}), []string{"a", "b"}, false},
		{"8: missing toolRisk, no defaultRisk", srv(accessApproveWrites, "Intern", "", map[string]string{"a": "read"}), []string{"b"}, false},
		{"8: missing toolRisk, defaultRisk read", srv(accessApproveWrites, "Intern", "read", nil), []string{"b"}, true},
		{"propose is not read", srv(accessApproveWrites, "Intern", "propose", nil), []string{"a"}, false},
		{"9: Fortrolig", srv(accessApproveWrites, "Fortrolig", "read", nil), []string{"a"}, false},
		{"10: readOnlyHint is ignored", srv(accessApproveWrites, "Intern", "", nil), []string{"b"}, false},
		{"Open, write tool", srv(accessOpen, "Intern", "", nil), []string{"a", "b"}, true},
		{"Open read from an old pod on Fortrolig", srv(accessOpen, "Fortrolig", "read", nil), []string{"a"}, false},
		{"Open, a later tool no longer listed", srv(accessOpen, "Intern", "", nil), []string{"a", "gone"}, false},
	} {
		if got := levelCovers(c.spec, c.tools); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// 3, 11, 19: classification of a new generation.
func TestClassifyConsumerAccess(t *testing.T) {
	spec := func(level string, risk map[string]string, tools ...string) json.RawMessage {
		raw, _ := json.Marshal(MCPServerSpec{ConsumerAccess: level, DataCategory: "Intern", AllowedTools: tools, ToolRisk: risk})
		return raw
	}
	for _, c := range []struct {
		name       string
		prev, next json.RawMessage
		escalates  bool
	}{
		{"3: looser level", spec("", nil, "a"), spec(accessApproveWrites, nil, "a"), true},
		{"3: ApproveWrites to Open", spec(accessApproveWrites, nil, "a"), spec(accessOpen, nil, "a"), true},
		{"5: stricter level publishes", spec(accessOpen, nil, "a"), spec(accessApproveWrites, nil, "a"), false},
		{"5: to unset publishes", spec(accessApproveWrites, nil, "a"), spec("", nil, "a"), false},
		{"11: Write to Read under Open", spec(accessOpen, map[string]string{"a": "write"}, "a"), spec(accessOpen, map[string]string{"a": "read"}, "a"), true},
		{"19: stricter level and a new tool", spec(accessOpen, nil, "a"), spec("", nil, "a", "b"), true},
		{"non-string level escalates", spec("", nil, "a"), json.RawMessage(`{"consumerAccess":1,"dataCategory":"Intern","allowedTools":["a"]}`), true},
		{"unknown level escalates", spec("", nil, "a"), json.RawMessage(`{"consumerAccess":"Other","dataCategory":"Intern","allowedTools":["a"]}`), true},
	} {
		if got := model.Classify(c.prev, c.next, false); got.Escalates != c.escalates {
			t.Errorf("%s: escalates %v (%v), want %v", c.name, got.Escalates, got.Reasons, c.escalates)
		}
	}
}

// A Level grant a narrowing revoked on a pending generation is pending again:
// it does not count toward publishing, and the owner team can grant it (Consent).
func TestRealPostgresConsumerAccessRevokedLevelIsPending(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", withAccess(accessOpen, readRisk), "lookup")
	e.publishAccess("legacy", nil, "lookup")
	p := submitStudio(e, "two", "team-b/kodeverk=lookup", "team-b/legacy=lookup")
	if _, g := e.grantOf("two"); !g.Granted || g.Basis != "Level" {
		t.Fatalf("Open must grant by level: %+v", g)
	}
	e.putAccess("kodeverk", readRisk, "lookup")
	hash := map[string]string{}
	for _, g := range p.Status.Grants {
		hash[g.ServerRef.key()] = g.ContentHash
	}
	e.want(200, "POST", nsBase+"aksel-studio/agentprofiles/two/approval", person("B444444"), grantBody(1, "team-b/legacy", hash["team-b/legacy"]))
	if q, g := e.grantOf("two"); q.Status.PublishedGeneration != 0 || g.GrantedAt != nil || g.Basis != "Level" {
		t.Fatalf("a revoked Level grant must keep the generation pending and show as waiting: %+v %+v", g, q.Status)
	}
	e.want(200, "POST", nsBase+"aksel-studio/agentprofiles/two/approval", person("B444444"), grantBody(1, "team-b/kodeverk", hash["team-b/kodeverk"]))
	if q, g := e.grantOf("two"); !g.Granted || g.Basis != "Consent" || q.Status.PublishedGeneration != 1 {
		t.Fatalf("the owner team's grant after a level revoke is Consent and publishes: %+v %+v", g, q.Status)
	}
}

// A tool the server no longer lists is not covered: removing it (a narrowing)
// revokes the Level grant. The team then submits the same spec again and gets
// a new pending generation, not a metadata-only update.
func TestRealPostgresConsumerAccessToolRemovedRevokes(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", withAccess(accessOpen, nil), "lookup", "other")
	submitStudio(e, "user", "team-b/kodeverk=other")
	submitStudio(e, "lk", "team-b/kodeverk=lookup")
	if _, g := e.grantOf("user"); !g.Granted || g.Basis != "Level" {
		t.Fatalf("Open must grant by level: %+v", g)
	}
	if n := e.putAccess("kodeverk", withAccess(accessOpen, nil), "lookup"); n.Status.Pending != nil {
		t.Fatalf("removing a tool must publish at once: %+v", n.Status)
	}
	u, g := e.grantOf("user")
	if g.Granted {
		t.Fatalf("a removed tool must revoke the Level grant: %+v", g)
	}
	if r := condOfV1(u.Status.Conditions, "Ready"); r.Reason != "GrantRevoked" || !r.LastTransitionTime.Equal(e.grantRevokedAt("user", "team-b/kodeverk")) {
		t.Fatalf("Ready = %+v, want GrantRevoked at the level revoke", r)
	}
	if _, g := e.grantOf("lk"); !g.Granted {
		t.Fatalf("a tool still listed keeps its Level grant: %+v", g)
	}
	e.putAccess("kodeverk", nil, "lookup")
	p, _ := e.grantOf("lk")
	q := decodeProfile(t, e.want(200, "PUT", nsBase+"aksel-studio/agentprofiles/lk", person("A111111"), profileJSON("aksel-studio", "lk", p.Metadata.ResourceVersion, "team-b/kodeverk=lookup")))
	if q.Status.Pending == nil || q.Status.Pending.Generation != 2 {
		t.Fatalf("an identical resubmission after a level revoke must make a new pending generation: %+v", q.Status)
	}
}

func (e *apisEnv) grantRevokedAt(profile, server string) time.Time {
	e.t.Helper()
	var at time.Time
	if err := e.db.pool.QueryRow(e.t.Context(), `SELECT revoked_at FROM agent_profile_grants WHERE namespace = 'aksel-studio' AND name = $1 AND server = $2 AND revoked_at IS NOT NULL`, profile, server).Scan(&at); err != nil {
		e.t.Fatal(err)
	}
	return at.UTC()
}

// Ready turns False at the first revoked grant of the published generation, by
// the level or by the owner team; a second revocation does not move the time.
// Red when readyAt takes the latest revocation event, or leaves out the level's.
func TestRealPostgresConsumerAccessReadyAtFirstRevoke(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", withAccess(accessOpen, nil), "lookup", "other")
	e.publishAccess("k2", withAccess(accessOpen, nil), "lookup", "other")
	submitStudio(e, "two", "team-b/kodeverk=other", "team-b/k2=other")
	e.putAccess("kodeverk", withAccess(accessOpen, nil), "lookup")
	first := e.grantRevokedAt("two", "team-b/kodeverk")
	e.want(200, "POST", nsBase+"aksel-studio/agentprofiles/two/revocation", person("B444444"),
		`{"reason":"no","serverRef":{"group":"fleet.nav.no","kind":"MCPServer","namespace":"team-b","name":"k2"}}`)
	if second := e.grantRevokedAt("two", "team-b/k2"); !second.After(first) {
		t.Fatalf("second revoke at %s, first at %s", second, first)
	}
	p, _ := e.grantOf("two")
	if r := condOfV1(p.Status.Conditions, "Ready"); r.Reason != "GrantRevoked" || !r.LastTransitionTime.Equal(first) {
		t.Fatalf("Ready = %+v, want GrantRevoked at %s", r, first)
	}
}

// A revoked MCPServer turns Ready False at the server's revocation, not at the
// profile's publish time. Red when readyAt ignores server_versions.revoked_at.
func TestRealPostgresReadyAtServerRevoke(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", withAccess(accessOpen, nil), "lookup")
	submitStudio(e, "srv", "team-b/kodeverk=lookup")
	e.want(200, "POST", nsBase+"team-b/mcpservers/kodeverk/revocation", person("P999999"), `{"reason":"incident"}`)
	var revoked time.Time
	if err := e.db.pool.QueryRow(e.t.Context(), `SELECT min(revoked_at) FROM server_versions WHERE namespace = 'team-b' AND name = 'kodeverk'`).Scan(&revoked); err != nil {
		t.Fatal(err)
	}
	p, g := e.grantOf("srv")
	if g.Reason != "ServerRevoked" {
		t.Fatalf("grant = %+v, want ServerRevoked", g)
	}
	if r := condOfV1(p.Status.Conditions, "Ready"); r.Reason != "GrantRevoked" || !r.LastTransitionTime.Equal(revoked.UTC()) {
		t.Fatalf("Ready = %+v, want GrantRevoked at %s", r, revoked.UTC())
	}
}

// A rollback that restores a tool on an Open server widens: a tool the server
// does not list is never covered.
func TestLevelWidens(t *testing.T) {
	open1 := MCPServerSpec{ConsumerAccess: accessOpen, DataCategory: "Intern", AllowedTools: []string{"a"}}
	open2 := MCPServerSpec{ConsumerAccess: accessOpen, DataCategory: "Intern", AllowedTools: []string{"a", "b"}}
	if !levelWidens(open1, open2) {
		t.Fatal("restoring a tool under Open must widen")
	}
	if levelWidens(open2, open1) {
		t.Fatal("removing a tool must not widen")
	}
	if levelCovers(open2, nil) {
		t.Fatal("no tools covers nothing")
	}
}

// An owner team's revoke of a Level grant is its own decision: an identical
// resubmission stays a metadata update and the level does not give it back.
func TestRealPostgresConsumerAccessOwnerRevokeSticks(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", withAccess(accessOpen, readRisk), "lookup")
	submitStudio(e, "user", "team-b/kodeverk=lookup")
	e.want(200, "POST", nsBase+"aksel-studio/agentprofiles/user/revocation", person("B444444"),
		`{"reason":"no","serverRef":{"group":"fleet.nav.no","kind":"MCPServer","namespace":"team-b","name":"kodeverk"}}`)
	p, g := e.grantOf("user")
	if g.Granted || g.Basis != "Consent" || g.Reason != "AccessRevoked" {
		t.Fatalf("an owner revoke is Consent and shown as revoked: %+v", g)
	}
	// The profile stays published, but runs are refused, so it is not ready.
	if i := slices.IndexFunc(p.Status.Conditions, func(c Condition) bool { return c.Type == "Ready" }); i < 0 || p.Status.Conditions[i].Status != "False" || p.Status.Conditions[i].Reason != "GrantRevoked" {
		t.Fatalf("a revoked grant must make Ready False/GrantRevoked: %+v", p.Status.Conditions)
	}
	q := decodeProfile(t, e.want(200, "PUT", nsBase+"aksel-studio/agentprofiles/user", person("A111111"), profileJSON("aksel-studio", "user", p.Metadata.ResourceVersion, "team-b/kodeverk=lookup")))
	if q.Status.Pending != nil || q.Status.PublishedGeneration != 1 {
		t.Fatalf("an identical resubmission after an owner revoke must not make a new generation: %+v", q.Status)
	}
	if _, g := e.grantOf("user"); g.Granted {
		t.Fatalf("the level must not give back an owner-revoked grant: %+v", g)
	}
	// A pending generation shows its own grants; Ready still follows the published one.
	e.publishAccess("other", readRisk, "lookup")
	r := decodeProfile(t, e.want(200, "PUT", nsBase+"aksel-studio/agentprofiles/user", person("A111111"), profileJSON("aksel-studio", "user", q.Metadata.ResourceVersion, "team-b/kodeverk=lookup", "team-b/other=lookup")))
	if r.Status.Pending == nil || r.Status.PublishedGeneration != 1 {
		t.Fatalf("a changed spec must wait as a pending generation: %+v", r.Status)
	}
	if i := slices.IndexFunc(r.Status.Conditions, func(c Condition) bool { return c.Type == "Ready" }); i < 0 || r.Status.Conditions[i].Reason != "GrantRevoked" {
		t.Fatalf("a pending generation must not hide the published one's revoked grant: %+v", r.Status.Conditions)
	}
}

// The deferred grant after a widening checks blocked content, as grantProfile
// does: a pending generation whose content is blocked gets no Level grant.
func TestRealPostgresConsumerAccessDeferredGrantSkipsBlocked(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", readRisk, "lookup")
	submitStudio(e, "blocked", "team-b/kodeverk=lookup")
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_generations SET blocked = true WHERE namespace = 'aksel-studio' AND name = 'blocked'`); err != nil {
		t.Fatal(err)
	}
	w := e.putAccess("kodeverk", withAccess(accessOpen, readRisk), "lookup")
	e.want(200, "POST", nsBase+"team-b/mcpservers/kodeverk/approval", person("P999999"), approval(2, w.Status.Pending.ContentHash))
	if _, g := e.grantOf("blocked"); g.Granted || g.Basis != "" {
		t.Fatalf("blocked content must get no Level grant: %+v", g)
	}
}

// Lock order (README «Consumer access»): kill switch, profile, then server.
// The deferred grant after a widening must hold the profile row while it waits
// on a server row a publish holds; taking the server first would invert the
// order of profile submission and could deadlock.
func TestRealPostgresConsumerAccessDeferredGrantLockOrder(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", readRisk, "lookup")
	p := submitStudio(e, "late", "team-b/kodeverk=lookup")
	ctx := context.Background()
	if _, err := e.db.pool.Exec(ctx, `UPDATE server_versions SET spec = spec || '{"consumerAccess":"Open"}' WHERE namespace = 'team-b' AND name = 'kodeverk'`); err != nil {
		t.Fatal(err)
	}
	tx, err := e.db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SELECT 1 FROM servers WHERE namespace = 'team-b' AND name = 'kodeverk' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.db.grantPendingByLevel(ctx, caller{Ident: "P999999", Kind: "User"}, []pendingRef{{NS: "aksel-studio", Name: "late", Gen: p.Status.Pending.Generation}})
	}()
	waitForLockWait(t, e.db)
	if _, err = tx.Exec(ctx, `SAVEPOINT p`); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `SELECT 1 FROM agent_profile_resources WHERE namespace = 'aksel-studio' AND name = 'late' FOR UPDATE NOWAIT`); err == nil {
		t.Error("the deferred grant waited on the server without holding the profile row: lock order inverted")
	}
	_ = tx.Rollback(ctx)
	<-done
	if _, g := e.grantOf("late"); !g.Granted || g.Basis != "Level" {
		t.Fatalf("after the publish, the deferred grant is given: %+v", g)
	}
}

// A blocked published server version gives no level: no Level grant.
func TestRealPostgresConsumerAccessBlockedServerVersionNoLevel(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", withAccess(accessOpen, readRisk), "lookup")
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE server_versions SET blocked = true WHERE namespace = 'team-b' AND name = 'kodeverk'`); err != nil {
		t.Fatal(err)
	}
	submitStudio(e, "b", "team-b/kodeverk=lookup")
	if _, g := e.grantOf("b"); g.Granted {
		t.Fatalf("a blocked server version must give no Level grant: %+v", g)
	}
}

// A pending generation whose grant hash is not canonical (legacy v0:) gets no
// Level grant, as grantProfile refuses it with ContentHashMismatch.
func TestRealPostgresConsumerAccessLegacyGrantHashNoLevel(t *testing.T) {
	e := newApisEnv(t)
	e.publishAccess("kodeverk", readRisk, "lookup")
	p := submitStudio(e, "legacy", "team-b/kodeverk=lookup")
	ctx := context.Background()
	if _, err := e.db.pool.Exec(ctx, `UPDATE agent_profile_generations SET grant_hashes = '{"team-b/kodeverk":"v0:legacy"}' WHERE namespace = 'aksel-studio' AND name = 'legacy'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `UPDATE server_versions SET spec = spec || '{"consumerAccess":"Open"}' WHERE namespace = 'team-b' AND name = 'kodeverk'`); err != nil {
		t.Fatal(err)
	}
	e.db.grantPendingByLevel(ctx, caller{Ident: "P999999", Kind: "User"}, []pendingRef{{NS: "aksel-studio", Name: "legacy", Gen: p.Status.Pending.Generation}})
	var n int
	if err := e.db.pool.QueryRow(ctx, `SELECT count(*) FROM agent_profile_grants WHERE namespace = 'aksel-studio' AND name = 'legacy'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("a legacy grant hash must get no Level grant, got %d rows", n)
	}
}
