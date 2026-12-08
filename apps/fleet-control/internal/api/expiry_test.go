package api

import (
	"context"
	"strings"
	"testing"
	"time"
)

// age moves a generation's submission back by d.
func age(t *testing.T, e *apisEnv, table, name string, d time.Duration) {
	t.Helper()
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE `+table+` SET created_at = created_at - $2::interval WHERE name = $1`, name, d); err != nil {
		t.Fatal(err)
	}
}

func expiredAudits(t *testing.T, e *apisEnv, name string) int {
	t.Helper()
	var n int
	if err := e.db.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_events WHERE action = 'approval_expired' AND name = $1 AND detail->>'outcome' = 'expired'`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A pending server generation is approvable for 30 days, then refused with
// 410 PendingExpired and an audit row; the same content can be submitted again (#2731).
func TestRealPostgresServerPendingExpires(t *testing.T) {
	e := newApisEnv(t)
	e.srv.operatorTeam = "copilot" // only the platform team approves (#2634); C222222 is a member
	base := nsBase + "team-a/mcpservers"
	m := decodeServer(t, e.want(201, "POST", base, person("A111111"), serverJSON("team-a", "old", "", "t")))
	if p := m.Status.Pending; p == nil || p.ExpiresAt == nil || time.Until(*p.ExpiresAt) < 29*24*time.Hour {
		t.Fatalf("pending must carry expiresAt about 30 days ahead: %+v", m.Status.Pending)
	}
	n := decodeServer(t, e.want(201, "POST", base, person("A111111"), serverJSON("team-a", "fresh", "", "t")))
	age(t, e, "server_versions", "old", 31*24*time.Hour)
	age(t, e, "server_versions", "fresh", 29*24*time.Hour)

	// An owner-team member outside the platform team is refused before expiry is checked, and writes no audit row.
	if code, _ := e.do("POST", base+"/old/approval", person("A222222"), approval(1, m.Status.Pending.ContentHash)); code != 403 {
		t.Fatalf("owner-team approval: want 403, got %d", code)
	}
	code, out := e.do("POST", base+"/old/approval", person("C222222"), approval(1, m.Status.Pending.ContentHash))
	if code != 410 || !strings.Contains(out, `"reason":"PendingExpired"`) {
		t.Fatalf("expired approval: want 410 PendingExpired, got %d %s", code, out)
	}
	if got := expiredAudits(t, e, "old"); got != 1 {
		t.Fatalf("want one approval_expired audit row, got %d", got)
	}
	e.want(200, "POST", base+"/fresh/approval", person("C222222"), approval(1, n.Status.Pending.ContentHash))

	cur := decodeServer(t, e.want(200, "GET", base+"/old", person("A111111"), ""))
	re := decodeServer(t, e.want(200, "PUT", base+"/old", person("A111111"), serverJSON("team-a", "old", cur.Metadata.ResourceVersion, "t")))
	if re.Status.Pending == nil || re.Status.Pending.Generation != 2 {
		t.Fatalf("resubmitting the same content must make a new generation: %+v", re.Status.Pending)
	}
	e.want(200, "POST", base+"/old/approval", person("C222222"), approval(2, re.Status.Pending.ContentHash))
}

// A partly granted profile lapses with its generation; another profile is
// unaffected, and the six months run from the oldest grant (#2731).
func TestRealPostgresProfilePartialGrantExpires(t *testing.T) {
	e := newApisEnv(t)
	e.publish("copilot", "dolly", "C222222", "A111111", "hent")
	e.publish("team-b", "kodeverk", "B444444", "B555555", "lookup")
	base := nsBase + "aksel-studio/agentprofiles"
	owner := map[string]string{"copilot/dolly": "C222222", "team-b/kodeverk": "B444444"}
	hashes := func(p AgentProfileV1) map[string]string {
		h := map[string]string{}
		for _, g := range p.Status.Grants {
			h[g.ServerRef.key()] = g.ContentHash
		}
		return h
	}
	old := decodeProfile(t, e.want(201, "POST", base, person("A111111"), profileJSON("aksel-studio", "old", "", "copilot/dolly=hent", "team-b/kodeverk=lookup")))
	if old.Status.Pending == nil || old.Status.Pending.ExpiresAt == nil {
		t.Fatalf("pending profile must carry expiresAt: %+v", old.Status.Pending)
	}
	other := decodeProfile(t, e.want(201, "POST", base, person("A111111"), profileJSON("aksel-studio", "other", "", "copilot/dolly=hent", "team-b/kodeverk=lookup")))
	h, ho := hashes(old), hashes(other)
	wantLapse := func(name, server, hash string) {
		t.Helper()
		var count int
		var matches bool
		if err := e.db.pool.QueryRow(t.Context(), `SELECT count(*), COALESCE(bool_and(generation = 1
			AND detail->>'server' = $2 AND detail->>'contentHash' = $3), false)
			FROM audit_events WHERE resource_kind = 'AgentProfile' AND namespace = 'aksel-studio'
			AND name = $1 AND action = 'grant_lapsed'`, name, server, hash).Scan(&count, &matches); err != nil {
			t.Fatal(err)
		}
		if count != 1 || !matches {
			t.Fatalf("%s: want one grant_lapsed for generation 1 and server %s; got %d rows, details match: %t", name, server, count, matches)
		}
	}
	e.want(200, "POST", base+"/old/approval", person(owner["team-b/kodeverk"]), grantBody(1, "team-b/kodeverk", h["team-b/kodeverk"]))
	// Older grants can have no actor OID.
	if _, err := e.db.pool.Exec(t.Context(), `UPDATE agent_profile_grants SET granted_by_oid = NULL WHERE namespace = 'aksel-studio' AND name = 'old'`); err != nil {
		t.Fatal(err)
	}
	age(t, e, "agent_profile_generations", "old", 31*24*time.Hour)
	age(t, e, "agent_profile_generations", "other", 29*24*time.Hour)

	code, out := e.do("POST", base+"/old/approval", person(owner["copilot/dolly"]), grantBody(1, "copilot/dolly", h["copilot/dolly"]))
	if code != 410 || !strings.Contains(out, `"reason":"PendingExpired"`) {
		t.Fatalf("last grant on an expired generation: want 410 PendingExpired, got %d %s", code, out)
	}
	if got := expiredAudits(t, e, "old"); got != 1 {
		t.Fatalf("want one approval_expired audit row, got %d", got)
	}
	wantLapse("old", "team-b/kodeverk", h["team-b/kodeverk"])
	e.wantReason(410, ReasonPendingExpired, "POST", base+"/old/approval", person(owner["copilot/dolly"]), grantBody(1, "copilot/dolly", h["copilot/dolly"]))
	wantLapse("old", "team-b/kodeverk", h["team-b/kodeverk"])
	// Another profile inside its window still takes grants.
	e.want(200, "POST", base+"/other/approval", person(owner["copilot/dolly"]), grantBody(1, "copilot/dolly", ho["copilot/dolly"]))
	fresh := decodeProfile(t, e.want(200, "GET", base+"/other", person("A111111"), ""))
	e.want(200, "PUT", base+"/other", person("A111111"), profileJSON("aksel-studio", "other", fresh.Metadata.ResourceVersion, "copilot/dolly=hent"))
	wantLapse("other", "copilot/dolly", ho["copilot/dolly"])

	cur := decodeProfile(t, e.want(200, "GET", base+"/old", person("A111111"), ""))
	re := decodeProfile(t, e.want(200, "PUT", base+"/old", person("A111111"), profileJSON("aksel-studio", "old", cur.Metadata.ResourceVersion, "copilot/dolly=hent", "team-b/kodeverk=lookup")))
	if re.Status.Pending == nil || re.Status.Pending.Generation != 2 {
		t.Fatalf("resubmitting must make a new generation: %+v", re.Status.Pending)
	}
	wantLapse("old", "team-b/kodeverk", h["team-b/kodeverk"])
	h = hashes(re)
	e.want(200, "POST", base+"/old/approval", person(owner["team-b/kodeverk"]), grantBody(2, "team-b/kodeverk", h["team-b/kodeverk"]))
	if _, err := e.db.pool.Exec(context.Background(), `UPDATE agent_profile_grants SET granted_at = granted_at - interval '10 days' WHERE name = 'old' AND generation = 2`); err != nil {
		t.Fatal(err)
	}
	e.teamApprove(base+"/old", 2, re.Status.Pending.ContentHash)
	e.want(200, "POST", base+"/old/approval", person(owner["copilot/dolly"]), grantBody(2, "copilot/dolly", h["copilot/dolly"]))
	pub := decodeProfile(t, e.want(200, "GET", base+"/old", person("A111111"), ""))
	// Durations, not calendar months: six months from the oldest grant (10 days ago) is at most
	// 174 days away, from the newest at least 181, on every date.
	if pub.Status.ExpiresAt == nil || pub.Status.ExpiresAt.After(time.Now().Add(178*24*time.Hour)) {
		t.Fatalf("expiry must run from the oldest grant: %v", pub.Status.ExpiresAt)
	}
}

// grant_lapsed is written once per unrevoked grant, never for a revoked one,
// and not again after a retry or after audit retention removed the first rows.
func TestRealPostgresProfileGrantLapsedOncePerGrant(t *testing.T) {
	e := newApisEnv(t)
	e.publish("copilot", "dolly", "C222222", "A111111", "hent")
	e.publish("team-b", "kodeverk", "B444444", "B555555", "lookup")
	e.publish("team-a", "docs", "A222222", "A111111", "read")
	e.publish("team-a", "wiki", "A222222", "A111111", "read")
	base := nsBase + "aksel-studio/agentprofiles"
	owner := map[string]string{"copilot/dolly": "C222222", "team-b/kodeverk": "B444444", "team-a/docs": "A222222", "team-a/wiki": "A222222"}
	p := decodeProfile(t, e.want(201, "POST", base, person("A111111"), profileJSON("aksel-studio", "lapse", "", "copilot/dolly=hent", "team-b/kodeverk=lookup", "team-a/docs=read", "team-a/wiki=read")))
	h := map[string]string{}
	for _, g := range p.Status.Grants {
		h[g.ServerRef.key()] = g.ContentHash
	}
	for _, s := range []string{"team-b/kodeverk", "team-a/docs", "team-a/wiki"} {
		e.want(200, "POST", base+"/lapse/approval", person(owner[s]), grantBody(1, s, h[s]))
	}
	if _, err := e.db.pool.Exec(t.Context(), `UPDATE agent_profile_grants SET revoked_at = now() WHERE name = 'lapse' AND server = 'team-a/docs'`); err != nil {
		t.Fatal(err)
	}
	age(t, e, "agent_profile_generations", "lapse", 31*24*time.Hour)
	lapsed := func() string {
		t.Helper()
		var got string
		if err := e.db.pool.QueryRow(t.Context(), `SELECT COALESCE(string_agg(detail->>'server' || '=' || (detail->>'contentHash'), ',' ORDER BY detail->>'server'), '')
			FROM audit_events WHERE action = 'grant_lapsed' AND name = 'lapse'`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	want := "team-a/wiki=" + h["team-a/wiki"] + ",team-b/kodeverk=" + h["team-b/kodeverk"]
	e.wantReason(410, ReasonPendingExpired, "POST", base+"/lapse/approval", person(owner["copilot/dolly"]), grantBody(1, "copilot/dolly", h["copilot/dolly"]))
	if got := lapsed(); got != want {
		t.Fatalf("after expiry: want %q, got %q", want, got)
	}
	e.wantReason(410, ReasonPendingExpired, "POST", base+"/lapse/approval", person(owner["copilot/dolly"]), grantBody(1, "copilot/dolly", h["copilot/dolly"]))
	if got := lapsed(); got != want {
		t.Fatalf("after retry: want %q, got %q", want, got)
	}
	ageAudit(t, e.db)
	if got := lapsed(); got != "" {
		t.Fatalf("retention should have removed the audit rows, got %q", got)
	}
	e.wantReason(410, ReasonPendingExpired, "POST", base+"/lapse/approval", person(owner["copilot/dolly"]), grantBody(1, "copilot/dolly", h["copilot/dolly"]))
	if got := lapsed(); got != "" {
		t.Fatalf("after retention: a lapse must not be logged again, got %q", got)
	}
}
