package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestCheckSwitches(t *testing.T) {
	for name, tc := range map[string]struct {
		env     map[string]string
		wantErr bool
	}{
		"all_unset":         {nil, false},
		"runtime_false":     {map[string]string{"RUNTIME_ENABLED": "false"}, false},
		"runtime_true":      {map[string]string{"RUNTIME_ENABLED": "true"}, true},
		"runtime_garbage":   {map[string]string{"RUNTIME_ENABLED": "1"}, true},
		"runtime_uppercase": {map[string]string{"RUNTIME_ENABLED": "TRUE"}, true},
		"vertex_on":         {map[string]string{"FLEET_VERTEX_PROXY": "on"}, true},
		"vertex_garbage":    {map[string]string{"FLEET_VERTEX_PROXY": "true"}, true},
		"vertex_empty":      {map[string]string{"FLEET_VERTEX_PROXY": ""}, false},
	} {
		if err := checkSwitches(env(tc.env)); (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", name, err, tc.wantErr)
		}
	}
}

func TestMuxServesOnlyHealth(t *testing.T) {
	for path, want := range map[string]int{"/health": 200, "/ready": 200, "/": 404, "/runtime/v1/claim": 404, "/v1/models/gemini-4-neon:generateContent": 404} {
		rec := httptest.NewRecorder()
		newMux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Errorf("%s: %d, want %d", path, rec.Code, want)
		}
	}
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/health", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /health: %d", rec.Code)
	}
}

// The dev manifest keeps the app off: switches fixed, no ingress, no prod file.
func TestManifestStaysOff(t *testing.T) {
	b, err := os.ReadFile(".nais/app.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m := string(b)
	for _, want := range []string{"name: RUNTIME_ENABLED\n      value: \"false\"", "application: fleet-control"} {
		if !strings.Contains(m, want) {
			t.Errorf("manifest lacks %q", want)
		}
	}
	for _, bad := range []string{"\n  ingresses:", "name: FLEET_VERTEX_PROXY", "inbound:", "azure:"} {
		if strings.Contains(m, bad) {
			t.Errorf("manifest has %q", bad)
		}
	}
	if _, err := os.Stat(".nais/prod-gcp.yaml"); err == nil {
		t.Error("prod manifest must not exist")
	}
}
