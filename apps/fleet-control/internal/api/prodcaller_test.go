package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"testing"
)

const prodExtraID = "55555555-5555-5555-5555-555555555555"

func prodCallerHandler(t *testing.T, mode string) http.Handler {
	t.Helper()
	a := testAuthz(t)
	if err := a.WithAdmins(prodExtraID, adminID); err != nil {
		t.Fatal(err)
	}
	s := newServer()
	s.prodCaller = prodCallerRoutes(mode)
	s.prodSubs = prodSubs{all: true}
	// No database: a request that passes the gate ends in 503, one that does not in 403 or 400.
	return s.routes(a, adminID, apisTeams, nil)
}

// The list is ADR 0002: one entry per route, exact patterns, no wildcard.
func TestProdCallerRoutesAreTheADRList(t *testing.T) {
	ns := apisPrefix + "/namespaces/{namespace}/"
	want := []string{
		"GET " + apisPrefix + "/whoami",
		"GET " + apisPrefix + "/mcpservers",
		"GET " + ns + "mcpservers", "POST " + ns + "mcpservers",
		"GET " + ns + "mcpservers/{name}", "PUT " + ns + "mcpservers/{name}",
		"GET " + ns + "mcpservers/{name}/history", "GET " + ns + "mcpservers/{name}/generations/{n}",
		"GET " + ns + "mcpservercatalogentries/{name}", "GET " + ns + "apps",
	}
	got := prodCallerRoutes(prodRoutesServers)
	if len(got) != len(want) {
		t.Errorf("%d routes, want %d: %v", len(got), len(want), got)
	}
	for _, p := range want {
		if _, ok := got[p]; !ok {
			t.Errorf("missing %s", p)
		}
	}
	for p := range got {
		if strings.Contains(p, "*") || strings.Contains(p, "...") {
			t.Errorf("wildcard in %s", p)
		}
	}
	for _, mode := range []string{"", "off", "V1-SERVERS", "v1-servers,x", " v1-servers"} {
		if got := prodCallerRoutes(mode); len(got) != 1 {
			t.Errorf("mode %q: %v, want whoami only", mode, got)
		}
	}
}

func TestProdCallerGate(t *testing.T) {
	const through = http.StatusServiceUnavailable
	tok := "user:" + prodExtraID + ":A111111"
	n := nsBase + "team-a/"
	type req struct{ method, path string }
	allowed := []req{
		{"GET", apisPrefix + "/whoami"},
		{"GET", apisPrefix + "/mcpservers"},
		{"GET", n + "mcpservers"}, {"POST", n + "mcpservers"},
		{"GET", n + "mcpservers/svc"}, {"PUT", n + "mcpservers/svc"},
		{"GET", n + "mcpservers/svc/history"}, {"GET", n + "mcpservers/svc/generations/1"},
		{"GET", n + "mcpservercatalogentries/svc"}, {"GET", n + "apps"},
	}
	denied := []req{
		{"GET", apisPrefix + "/"}, {"GET", apisPrefix + "/mcpservercatalogentries"}, {"GET", n + "mcpservercatalogentries"},
		{"DELETE", n + "mcpservers/svc"}, {"POST", n + "mcpservers/svc/approval"},
		{"POST", n + "mcpservers/svc/revocation"}, {"POST", n + "mcpservers/svc/rollback"},
		{"GET", apisPrefix + "/agentprofiles"}, {"GET", n + "agentprofiles"}, {"POST", n + "agentprofiles"},
		{"GET", n + "agentprofiles/p"}, {"PUT", n + "agentprofiles/p"}, {"POST", n + "agentprofiles/p/approval"},
		{"GET", n + "agentjobs"}, {"POST", n + "agentjobs"}, {"GET", n + "agentjobs/j"}, {"POST", n + "agentjobs/j/termination"},
		{"HEAD", apisPrefix + "/whoami"}, {"HEAD", n + "mcpservers"},
	}
	t.Run("switch on", func(t *testing.T) {
		h := prodCallerHandler(t, prodRoutesServers)
		for _, r := range allowed {
			if rec := do(t, h, r.method, r.path, tok, ""); rec.Code != through {
				t.Errorf("%s %s: got %d (%s), want %d (through the gate, no database)", r.method, r.path, rec.Code, rec.Body, through)
			}
		}
		for _, r := range denied {
			rec := do(t, h, r.method, r.path, tok, "")
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), ReasonUnknownClient) {
				t.Errorf("%s %s: got %d (%s), want 403 %s", r.method, r.path, rec.Code, rec.Body, ReasonUnknownClient)
			}
		}
	})
	t.Run("switch off", func(t *testing.T) {
		for _, mode := range []string{"", "nonsense"} {
			h := prodCallerHandler(t, mode)
			for _, r := range append(slices.Clone(allowed[1:]), denied...) {
				if rec := do(t, h, r.method, r.path, tok, ""); rec.Code != http.StatusForbidden {
					t.Errorf("mode %q %s %s: got %d, want 403", mode, r.method, r.path, rec.Code)
				}
			}
			if rec := do(t, h, "GET", apisPrefix+"/whoami", tok, ""); rec.Code != through {
				t.Errorf("mode %q whoami: got %d, want through the gate", mode, rec.Code)
			}
		}
	})
	t.Run("401 before 403", func(t *testing.T) {
		h := prodCallerHandler(t, prodRoutesServers)
		if rec := do(t, h, "GET", n+"agentjobs", "", ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("no token: got %d, want 401", rec.Code)
		}
	})
	t.Run("path tricks never reach a listed handler", func(t *testing.T) {
		h := prodCallerHandler(t, prodRoutesServers)
		for _, p := range []string{apisPrefix + "/whoami/", apisPrefix + "/whoami/x", n + "mcpservers/", n + "mcpservers/svc/", n + "mcpservers/svc/approval/", n + "mcpservers/../agentjobs", n + "mcpservers/%2e%2e/agentjobs", apisPrefix + "//namespaces/team-a/agentjobs", n + "mcpservers/svc/history/"} {
			for _, m := range []string{"GET", "POST", "PUT"} {
				if rec := do(t, h, m, p, tok, ""); rec.Code == through || rec.Code == http.StatusOK {
					t.Errorf("%s %s: got %d (%s), reached a handler", m, p, rec.Code, rec.Body)
				}
			}
		}
	})
	t.Run("denied route with an invalid name is still 403", func(t *testing.T) {
		h := prodCallerHandler(t, prodRoutesServers)
		if rec := do(t, h, "POST", nsBase+"Not_A_Label/agentjobs", tok, ""); rec.Code != http.StatusForbidden {
			t.Errorf("got %d (%s), want 403 before name validation", rec.Code, rec.Body)
		}
		if rec := do(t, h, "GET", nsBase+"Not_A_Label/mcpservers", tok, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("listed route, invalid namespace: got %d, want 400", rec.Code)
		}
	})
}

func TestProdCallerQuery(t *testing.T) {
	h := prodCallerHandler(t, prodRoutesServers)
	tok := "user:" + prodExtraID + ":A111111"
	list := apisPrefix + "/mcpservers"
	n := nsBase + "team-a/"
	for _, tc := range []struct {
		name, path string
		want       int
	}{
		{"no query", list, http.StatusServiceUnavailable},
		{"limit", list + "?limit=200", http.StatusServiceUnavailable},
		{"limit and continue", list + "?limit=1&continue=abc", http.StatusServiceUnavailable},
		{"old cursor", list + "?cursor=abc", http.StatusBadRequest},
		{"all=true", list + "?all=true", http.StatusBadRequest},
		{"limit over max", list + "?limit=201", http.StatusBadRequest},
		{"limit zero", list + "?limit=0", http.StatusBadRequest},
		{"limit negative", list + "?limit=-1", http.StatusBadRequest},
		{"limit text", list + "?limit=x", http.StatusBadRequest},
		{"limit empty", list + "?limit=", http.StatusBadRequest},
		{"limit twice", list + "?limit=1&limit=2", http.StatusBadRequest},
		{"continue empty", list + "?continue=", http.StatusBadRequest},
		{"continue too long", list + "?continue=" + strings.Repeat("a", 2049), http.StatusBadRequest},
		{"unknown key", list + "?limit=1&x=1", http.StatusBadRequest},
		{"key case", list + "?Limit=1", http.StatusBadRequest},
		{"bad escape", list + "?limit=%zz", http.StatusBadRequest},
		{"semicolon", list + "?limit=1;all=true", http.StatusBadRequest},
		{"limit on namespace list", n + "mcpservers?limit=1", http.StatusServiceUnavailable},
		{"continue on whoami", apisPrefix + "/whoami?continue=abc", http.StatusBadRequest},
		{"paging on history", n + "mcpservers/x/history?limit=1&continue=abc", http.StatusServiceUnavailable},
		{"unknown key on history", n + "mcpservers/x/history?all=true", http.StatusBadRequest},
		{"continue on a server", n + "mcpservers/x?continue=abc", http.StatusBadRequest},
		{"limit on apps", n + "apps?limit=1", http.StatusServiceUnavailable},
		{"query on whoami", apisPrefix + "/whoami?x=1", http.StatusBadRequest},
		{"query on apps", n + "apps?all=true", http.StatusBadRequest},
		{"query on get one", n + "mcpservers/svc?all=true", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(t, h, "GET", tc.path, tok, "")
			if rec.Code != tc.want || (tc.want == http.StatusBadRequest && !strings.Contains(rec.Body.String(), ReasonBadRequest)) {
				t.Errorf("got %d (%s), want %d", rec.Code, rec.Body, tc.want)
			}
		})
	}
}

// The person's own client keeps every query and route.
func TestProdCallerRulesDoNotApplyToPrimary(t *testing.T) {
	h := prodCallerHandler(t, "")
	tok := "user:" + adminID + ":A111111"
	if rec := do(t, h, "GET", apisPrefix+"/mcpservers?all=true", tok, ""); rec.Code == http.StatusForbidden || rec.Code == http.StatusBadRequest {
		t.Errorf("primary got %d, want the prod rules not to apply", rec.Code)
	}
}

func oidHash(oid string) string {
	sum := sha256.Sum256([]byte(oid))
	return hex.EncodeToString(sum[:])
}

func prodSubsHandler(t *testing.T, subs string) http.Handler {
	t.Helper()
	p, err := parseProdSubs(subs)
	if err != nil {
		t.Fatal(err)
	}
	a := testAuthz(t)
	if err := a.WithAdmins(prodExtraID, adminID); err != nil {
		t.Fatal(err)
	}
	s := newServer()
	s.prodCaller = prodCallerRoutes(prodRoutesServers)
	s.prodSubs = p
	return s.routes(a, adminID, apisTeams, nil)
}

func TestParseProdSubs(t *testing.T) {
	h := oidHash(testOid("A111111"))
	for _, ok := range []string{"", "all", h, h + "," + oidHash(testOid("A222222")), " " + h + " , " + h} {
		if _, err := parseProdSubs(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"  ", "ALL", h + ",,", h + ",\u0085" + h, "\u0085" + h, "\ufeff" + h, h + "\u00a0", "all," + h, h + ",all", strings.ToUpper(h), h[:63], h + "0", h + ",", ",", "x", "A111111", testOid("A111111"), strings.Repeat("g", 64), h + ",junk"} {
		if _, err := parseProdSubs(bad); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
	if _, err := New(Config{Authz: testAuthz(t), Teams: apisTeams, ProdCallerSubs: "junk"}); err == nil || !strings.Contains(err.Error(), "FLEET_PROD_CALLER_SUBS") {
		t.Errorf("New must fail on a malformed list, got %v", err)
	}
	a, err := New(Config{Authz: testAuthz(t), Teams: apisTeams, ProdCallerSubs: h, OperatorTeam: "team-b"})
	if err != nil {
		t.Fatal(err)
	}
	if !a.srv.prodSubs.allows(testOid("A111111")) || a.srv.prodSubs.allows(testOid("A222222")) {
		t.Error("New must install the parsed list")
	}
	if p, _ := parseProdSubs(""); p.allows(testOid("A111111")) {
		t.Error("empty list must allow nobody")
	}
	if p, _ := parseProdSubs("all"); p.allows("") {
		t.Error("all must still refuse an empty oid")
	}
}

func TestProdCallerPersonLimit(t *testing.T) {
	const through = http.StatusServiceUnavailable
	n := nsBase + "team-a/"
	one := "user:" + prodExtraID + ":A111111"
	two := "user:" + prodExtraID + ":A222222"
	noOid := "user:" + prodExtraID + ":A111111:A111111:"
	routes := []struct{ method, path string }{
		{"GET", apisPrefix + "/mcpservers"}, {"GET", n + "mcpservers"}, {"POST", n + "mcpservers"},
		{"GET", n + "mcpservers/svc"}, {"PUT", n + "mcpservers/svc"}, {"GET", n + "mcpservers/svc/history"},
		{"GET", n + "mcpservers/svc/generations/1"}, {"GET", n + "mcpservercatalogentries/svc"}, {"GET", n + "apps"},
	}
	whoami := apisPrefix + "/whoami"
	listed := oidHash(testOid("A111111"))
	for name, subs := range map[string]string{"hash": listed, "hash among others": oidHash(testOid("A333333")) + "," + listed, "all": "all"} {
		h := prodSubsHandler(t, subs)
		for _, r := range routes {
			if rec := do(t, h, r.method, r.path, one, ""); rec.Code != through {
				t.Errorf("%s: listed person %s %s: got %d, want through", name, r.method, r.path, rec.Code)
			}
		}
	}
	t.Run("other person is 403 on every route, whoami stays open", func(t *testing.T) {
		for _, subs := range []string{listed, ""} {
			h := prodSubsHandler(t, subs)
			who := two
			if subs == "" {
				who = one
			}
			for _, r := range routes {
				if rec := do(t, h, r.method, r.path, who, ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), ReasonUnknownClient) {
					t.Errorf("subs %q %s %s: got %d, want 403", subs, r.method, r.path, rec.Code)
				}
			}
			if rec := do(t, h, "GET", whoami, who, ""); rec.Code != through {
				t.Errorf("subs %q whoami: got %d, want through", subs, rec.Code)
			}
		}
	})
	t.Run("a hash of something else than the oid does not match", func(t *testing.T) {
		h := prodSubsHandler(t, oidHash("A111111")+","+oidHash(" "+testOid("A111111")))
		if rec := do(t, h, "GET", n+"mcpservers", one, ""); rec.Code != http.StatusForbidden {
			t.Errorf("got %d, want 403", rec.Code)
		}
	})
	t.Run("missing oid is 401 even with all", func(t *testing.T) {
		h := prodSubsHandler(t, "all")
		for _, p := range []string{n + "mcpservers", whoami} {
			if rec := do(t, h, "GET", p, noOid, ""); rec.Code != http.StatusUnauthorized {
				t.Errorf("%s: got %d, want 401", p, rec.Code)
			}
		}
	})
	t.Run("401 without a token", func(t *testing.T) {
		if rec := do(t, prodSubsHandler(t, "all"), "GET", n+"mcpservers", "", ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("got %d, want 401", rec.Code)
		}
	})
	t.Run("primary client is not limited", func(t *testing.T) {
		h := prodSubsHandler(t, "")
		if rec := do(t, h, "GET", n+"mcpservers", "user:"+adminID+":A111111", ""); rec.Code != through {
			t.Errorf("primary client: got %d, want through", rec.Code)
		}
	})
}
