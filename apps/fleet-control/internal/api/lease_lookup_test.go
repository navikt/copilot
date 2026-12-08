package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/navikt/copilot/fleet-control/internal/auth"
)

func runtimeGatewayAuthz(t *testing.T) *auth.Authz {
	t.Helper()
	a := testAuthz(t)
	if err := a.WithRuntimeGateway(runtimeGatewayID, "dev-gcp"); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestLeaseLookupConfig(t *testing.T) {
	a := runtimeGatewayAuthz(t)
	t.Setenv("FLEET_RUNTIME_CLIENT_IDS", "")
	t.Setenv("FLEET_RUNTIME_SWEEP_INTERVAL", "")
	for _, tc := range []struct {
		name, env string
		want      int
	}{
		{"off", "", http.StatusNotFound},
		{"on", "on", http.StatusServiceUnavailable},
		{"invalid", "yes", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FLEET_LEASE_LOOKUP", tc.env)
			api, err := New(Config{Authz: a, OperatorTeam: "team-b"})
			if tc.want == 0 {
				if err == nil || api != nil {
					t.Fatal("New accepted invalid FLEET_LEASE_LOOKUP")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := lookupPair(t, api.Handler(), otherUUID, otherUUID, runtimeGatewayID).Code; got != tc.want {
				t.Errorf("lookup status = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestLeaseLookupAuth(t *testing.T) {
	s := newServer()
	s.leaseLookup = true
	h := s.routes(runtimeGatewayAuthz(t), "", nil, nil)
	const rtClaims = `claims:{"idtyp":"app","azp":"` + runtimeGatewayID + `",`
	for _, tc := range []struct {
		name, token string
		want        int
	}{
		{"missing", "", http.StatusUnauthorized},
		// The Vertex proxy (#3575) and fleet-gateway's agent ingress (#3768); no database here, so 503 past the guard.
		{"gateway", gatewayID, http.StatusServiceUnavailable},
		{"registry", registryID, http.StatusForbidden},
		{"profile", appClientID, http.StatusForbidden},
		{"audience", rtClaims + `"aud":"unexpected"}`, http.StatusUnauthorized},
		{"issuer", rtClaims + `"iss":"https://unexpected.example"}`, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lookupPair(t, h, otherUUID, otherUUID, tc.token).Code; got != tc.want {
				t.Errorf("lookup status = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestLeaseLookupBadParams(t *testing.T) {
	s := newServer()
	s.leaseLookup = true
	s.orderer = testOrderer()
	h := s.routes(runtimeGatewayAuthz(t), "", nil, nil)
	for name, q := range map[string]string{
		"missing run":       "lease_id=" + otherUUID,
		"missing lease":     "run_uid=" + otherUUID,
		"uppercase":         "run_uid=" + strings.ToUpper(otherUUID) + "&lease_id=" + otherUUID,
		"not a uuid":        "run_uid=1&lease_id=" + otherUUID,
		"twice":             "run_uid=" + otherUUID + "&run_uid=" + otherUUID + "&lease_id=" + otherUUID,
		"old job parameter": "job_id=1&team=team-a&attempt=1",
	} {
		for _, path := range []string{leaseLookupPath, ordererPath} {
			caller := runtimeGatewayID
			if path == ordererPath {
				caller = gatewayID
			}
			if got := do(t, h, http.MethodGet, path+"?"+q, caller, "").Code; got != http.StatusBadRequest {
				t.Errorf("%s, %s = %d, want 400", path, name, got)
			}
		}
	}
}

func TestRuntimeGatewayOnlyOnLeaseLookup(t *testing.T) {
	const rtID = runtimeGatewayID
	s := newServer()
	s.leaseLookup = true
	h := s.routes(runtimeGatewayAuthz(t), "", nil, nil)
	if got := lookupPair(t, h, otherUUID, otherUUID, rtID).Code; got == http.StatusUnauthorized || got == http.StatusForbidden {
		t.Errorf("runtime gateway on lease lookup = %d, want past the guard", got)
	}
	for _, p := range []string{"/internal/v1/snapshots/routes", "/internal/v1/snapshots/registry"} {
		if got := do(t, h, http.MethodGet, p, rtID, "").Code; got != http.StatusForbidden {
			t.Errorf("runtime gateway on %s = %d, want 403", p, got)
		}
	}
	if got := do(t, h, http.MethodPost, leaseLookupPath+"?run_uid="+otherUUID+"&lease_id="+otherUUID, rtID, "").Code; got != http.StatusMethodNotAllowed {
		t.Errorf("POST lease lookup = %d, want 405", got)
	}
}
