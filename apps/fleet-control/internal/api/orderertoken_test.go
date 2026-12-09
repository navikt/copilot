package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOrdererTokenCallers(t *testing.T) {
	s := newServer()
	s.orderer = testOrderer()
	a := testAuthz(t)
	if err := a.WithRuntimeGateway(runtimeGatewayID, "dev-gcp"); err != nil {
		t.Fatal(err)
	}
	h := s.routes(a, adminID, testTeams, testRuntimeAuth(t))
	for name, tc := range map[string]struct {
		tok  string
		want int
	}{
		"proxy":    {runtimeGatewayID, http.StatusForbidden},
		"worker":   {runtimeID, http.StatusForbidden},
		"registry": {registryID, http.StatusForbidden},
		"person":   {person("A111111"), http.StatusUnauthorized},
		"none":     {"", http.StatusUnauthorized},
	} {
		if got := fetchRunToken(t, h, otherUUID, otherUUID, tc.tok).Code; got != tc.want {
			t.Errorf("%s: fetch = %d, want %d", name, got, tc.want)
		}
	}
}

func TestOrdererTokenOffNotMounted(t *testing.T) {
	h := newServer().routes(testAuthz(t), adminID, testTeams, testRuntimeAuth(t))
	if got := fetchRunToken(t, h, otherUUID, otherUUID, gatewayID).Code; got != http.StatusNotFound {
		t.Errorf("fetch with the feature off = %d, want 404", got)
	}
}

func TestOrdererTokensFromEnv(t *testing.T) {
	const key = "projects/nais-dev-1234/locations/europe-north1/keyRings/fleet-control/cryptoKeys/orderer-token"
	for name, tc := range map[string]struct {
		key, target, endpoint string
		on, err               bool
	}{
		"off":        {"", "", "", false, false},
		"on":         {key, "api://dev-gcp.copilot.fleet-gateway/.default", "http://texas/exchange", true, false},
		"no_target":  {key, "", "http://texas/exchange", false, true},
		"no_key":     {"", "api://dev-gcp.copilot.fleet-gateway/.default", "http://texas/exchange", false, true},
		"no_texas":   {key, "api://dev-gcp.copilot.fleet-gateway/.default", "", false, true},
		"bad_key":    {"projects/x", "api://dev-gcp.copilot.fleet-gateway/.default", "http://texas/exchange", false, true},
		"bad_target": {key, "dev-gcp:copilot:fleet-gateway", "http://texas/exchange", false, true},
		"only_texas": {"", "", "http://texas/exchange", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FLEET_ORDERER_TOKEN_KMS_KEY", tc.key)
			t.Setenv("FLEET_ORDERER_OBO_TARGET", tc.target)
			t.Setenv("NAIS_TOKEN_EXCHANGE_ENDPOINT", tc.endpoint)
			o, err := ordererTokensFromEnv()
			if (err != nil) != tc.err || (o != nil) != tc.on {
				t.Errorf("got %v, %v", o != nil, err)
			}
		})
	}
}

func TestCloudKMSAndTexasClients(t *testing.T) {
	var gotAAD string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_, _ = w.Write([]byte(`{"access_token":"meta"}`))
		case strings.HasSuffix(r.URL.Path, ":encrypt"):
			var in map[string][]byte
			_ = json.NewDecoder(r.Body).Decode(&in)
			gotAAD = string(in["additionalAuthenticatedData"])
			_ = json.NewEncoder(w).Encode(map[string][]byte{"ciphertext": append([]byte("c:"), in["plaintext"]...)})
		case strings.HasSuffix(r.URL.Path, ":decrypt"):
			http.Error(w, `{"error":"`+tokenMarker+`"}`, http.StatusBadRequest)
		case r.URL.Path == "/exchange":
			http.Error(w, `{"error_description":"`+tokenMarker+`"}`, http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	k := &cloudKMS{key: "projects/p/locations/l/keyRings/r/cryptoKeys/k", base: srv.URL + "/v1/", tokenURL: srv.URL + "/token", client: srv.Client()}
	if _, err := k.Seal(t.Context(), []byte("x"), []byte("aad-1")); err != nil || gotAAD != "aad-1" {
		t.Fatalf("seal err %v, aad %q", err, gotAAD)
	}
	_, err := k.Open(t.Context(), []byte("c"), []byte("aad-1"))
	_, err2 := (&texasOBO{endpoint: srv.URL + "/exchange", target: "t", client: srv.Client()}).Exchange(t.Context(), "u")
	for _, e := range []error{err, err2} {
		if e == nil || strings.Contains(e.Error(), tokenMarker) {
			t.Errorf("error %v: want an error without the body", e)
		}
	}
}

func TestOrdererClientsNoRedirect(t *testing.T) {
	var followed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed.Store(true)
			_, _ = w.Write([]byte(`{"access_token":"x"}`))
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	t.Setenv("FLEET_ORDERER_TOKEN_KMS_KEY", "projects/nais-dev-1234/locations/europe-north1/keyRings/fleet-control/cryptoKeys/orderer-token")
	t.Setenv("FLEET_ORDERER_OBO_TARGET", "api://dev-gcp.copilot.fleet-gateway/.default")
	t.Setenv("NAIS_TOKEN_EXCHANGE_ENDPOINT", srv.URL+"/exchange")
	o, err := ordererTokensFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.obo.Exchange(t.Context(), "u"); err == nil || followed.Load() {
		t.Errorf("redirect followed: err %v", err)
	}
}

func TestCallCtxBudget(t *testing.T) {
	short, cancel := context.WithTimeout(context.Background(), ordererReserve/2)
	defer cancel()
	if _, c, ok := callCtx(short); ok {
		c()
		t.Error("a call was allowed inside the reserve")
	}
	long, cancel2 := context.WithTimeout(context.Background(), ordererReserve+500*time.Millisecond)
	defer cancel2()
	c, cc, ok := callCtx(long)
	defer cc()
	if dl, _ := c.Deadline(); !ok || time.Until(dl) > 600*time.Millisecond {
		t.Errorf("budget not cut to the request's deadline minus the reserve: ok %v, left %v", ok, time.Until(dl))
	}
}
