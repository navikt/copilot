package main

import (
	"context"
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
		"vertex_on":         {map[string]string{"FLEET_VERTEX_PROXY": "on"}, false},
		"vertex_garbage":    {map[string]string{"FLEET_VERTEX_PROXY": "true"}, true},
		"vertex_empty":      {map[string]string{"FLEET_VERTEX_PROXY": ""}, false},
	} {
		if _, _, err := checkSwitches(env(tc.env)); (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", name, err, tc.wantErr)
		}
	}
}

func TestMuxServesOnlyHealth(t *testing.T) {
	for path, want := range map[string]int{"/health": 200, "/ready": 200, "/": 404, "/runtime/v1/claim": 404, "/v1/models/gemini-4-neon:generateContent": 404} {
		rec := httptest.NewRecorder()
		newMux(nil, nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Errorf("%s: %d, want %d", path, rec.Code, want)
		}
	}
	for _, p := range []string{"/health", "/ready"} {
		rec := httptest.NewRecorder()
		newMux(nil, nil).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, p, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: %d", p, rec.Code)
		}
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
	for _, bad := range []string{"\n  ingresses:", "name: FLEET_VERTEX_PROXY", "inbound:", "allowAllUsers", "cluster:", "gcp:", "\n---"} {
		if strings.Contains(m, bad) {
			t.Errorf("manifest has %q", bad)
		}
	}
	if strings.Count(m, "- application:") != 1 || !strings.Contains(m, "outbound:\n      rules:\n        - application: fleet-control\n          namespace: copilot\n") {
		t.Error("accessPolicy must hold exactly one outbound rule, to copilot/fleet-control")
	}
	if strings.Count(m, "- host:") != 3 || !strings.Contains(m, "- host: iamcredentials.googleapis.com\n") || !strings.Contains(m, "- host: aiplatform.eu.rep.googleapis.com\n") ||
		!strings.Contains(m, "- host: aiplatform.googleapis.com\n") {
		t.Error("external hosts must be exactly IAM Credentials, the Vertex EU endpoint and the cacheConfig endpoint")
	}
	if !strings.Contains(m, "azure:\n    application:\n      enabled: true\n      tenant: nav.no\n") {
		t.Error("azure.application must be enabled for Texas")
	}
	if _, err := os.Stat(".nais/prod-gcp.yaml"); err == nil {
		t.Error("prod manifest must not exist")
	}
}

// Dev only: the workflow lists one cluster, does not deploy PRs and has no prod path.
func TestWorkflowDevOnly(t *testing.T) {
	b, err := os.ReadFile("../../.github/workflows/fleet-gateway-runtime.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var live []string
	for _, l := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			live = append(live, l)
		}
	}
	w := strings.Join(live, "\n")
	for _, want := range []string{`nais-clusters: '["dev-gcp"]'`, "deploy-pr-to-dev: false"} {
		if strings.Count(w, want) != 1 {
			t.Errorf("workflow must hold %q once", want)
		}
	}
	for _, bad := range []string{"prod-gcp", "deploy-prod-after-dev", "deploy-pr-to-dev: true"} {
		if strings.Contains(w, bad) {
			t.Errorf("workflow has %q", bad)
		}
	}
	if strings.Count(w, "nais-clusters:") != 1 || strings.Count(w, "uses: ./.github/workflows/mise-build-deploy-nais.yaml") != 1 {
		t.Error("workflow must have one deploy job and one cluster list")
	}
}

// run must stop on a bad switch or port before it binds; a cancelled context makes a missed guard return nil.
func TestRunFailsClosedBeforeBinding(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, m := range map[string]map[string]string{
		"runtime_true":         {"RUNTIME_ENABLED": "true", "PORT": "8080"},
		"vertex_on_no_cluster": {"FLEET_VERTEX_PROXY": "on", "PORT": "8080"},
		"vertex_on_prod":       {"FLEET_VERTEX_PROXY": "on", "NAIS_CLUSTER_NAME": "prod-gcp", "PORT": "8080"},
		"vertex_on_no_price":   {"FLEET_VERTEX_PROXY": "on", "NAIS_CLUSTER_NAME": "dev-gcp", "PORT": "8080"},
		"port_zero":            {"PORT": "0"},
		"port_text":            {"PORT": "abc"},
		"port_big":             {"PORT": "65536"},
	} {
		if err := run(ctx, env(m), defaultSeams()); err == nil {
			t.Errorf("%s: run returned nil", name)
		}
	}
}
