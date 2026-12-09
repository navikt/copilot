package main

import (
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"text/template"

	"go.yaml.in/yaml/v3"
)

const fleetControlDevIngress = "https://fleet-control.intern.dev.nav.no/apis/fleet.nav.no/v1alpha1"

type manifestApplication struct {
	Spec struct {
		Fields       map[string]yaml.Node `yaml:",inline"`
		AccessPolicy struct {
			Inbound struct {
				Rules []map[string]string
			}
		} `yaml:"accessPolicy"`
	}
}

func TestFleetControlManifest(t *testing.T) {
	source := string(readManifestFile(t, "app.yaml"))
	dev := readManifestVars(t, "dev-gcp.yaml")
	prod := readManifestVars(t, "prod-gcp.yaml")
	for key := range dev {
		if _, ok := prod[key]; !ok {
			prod[key] = nil
		}
	}
	for key := range prod {
		if _, ok := dev[key]; !ok {
			dev[key] = nil
		}
	}

	for _, env := range []struct {
		name string
		vars map[string]any
		prod bool
	}{
		{"dev-gcp", dev, false},
		{"prod-gcp", prod, true},
	} {
		t.Run(env.name, func(t *testing.T) {
			app := decodeManifestApplication(t, renderManifest(t, source, env.vars))
			if err := checkManifestApplication(app, env.prod); err != nil {
				t.Fatal(err)
			}
		})
	}

	t.Run("rejects unsafe configuration", func(t *testing.T) {
		withIngress := maps.Clone(prod)
		withIngress["ingresses"] = []any{fleetControlDevIngress}
		if err := checkManifestApplication(decodeManifestApplication(t, renderManifest(t, source, withIngress)), true); err == nil {
			t.Fatal("accepted a production Application with an ingress")
		}
		// One field or rule at a time in the rendered dev rules.
		devApp := func() manifestApplication {
			app := decodeManifestApplication(t, renderManifest(t, source, dev))
			app.Spec.AccessPolicy.Inbound.Rules = slices.Clone(app.Spec.AccessPolicy.Inbound.Rules)
			return app
		}
		for name, mutate := range map[string]func(*manifestApplication){
			"duplicate cross-cluster rule": func(a *manifestApplication) {
				r := a.Spec.AccessPolicy.Inbound.Rules
				a.Spec.AccessPolicy.Inbound.Rules = append(slices.Clone(r), maps.Clone(r[len(r)-1]))
			},
			"wrong application": func(a *manifestApplication) {
				a.Spec.AccessPolicy.Inbound.Rules[len(a.Spec.AccessPolicy.Inbound.Rules)-1] = map[string]string{"application": "x", "namespace": "copilot", "cluster": "prod-gcp"}
			},
			"wrong namespace": func(a *manifestApplication) {
				a.Spec.AccessPolicy.Inbound.Rules[len(a.Spec.AccessPolicy.Inbound.Rules)-1] = map[string]string{"application": "my-copilot", "namespace": "other", "cluster": "prod-gcp"}
			},
			"extra field": func(a *manifestApplication) {
				a.Spec.AccessPolicy.Inbound.Rules[len(a.Spec.AccessPolicy.Inbound.Rules)-1]["extra"] = "x"
			},
		} {
			app := devApp()
			mutate(&app)
			if err := checkManifestApplication(app, false); err == nil {
				t.Errorf("dev accepted a bad cross-cluster rule (%s)", name)
			}
		}
		// Through the rendered YAML, so a broken binding of the rules turns the test red.
		const anchor = "        - application: my-copilot\n          namespace: copilot\n"
		if !strings.Contains(source, anchor) {
			t.Fatal("app.yaml no longer has the my-copilot inbound rule the control builds on")
		}
		// The dev-only variable must not make prod render the cross-cluster rule.
		leaked := maps.Clone(prod)
		leaked["my_copilot_inbound_cluster"] = "prod-gcp"
		if err := checkManifestApplication(decodeManifestApplication(t, renderManifest(t, source, leaked)), true); err == nil {
			t.Error("prod accepted the dev cross-cluster rule")
		}
		// The dev-only runtime rule must not reach prod either (#2686).
		leakedRuntime := maps.Clone(prod)
		leakedRuntime["fleet_gateway_runtime_dev"] = true
		if err := checkManifestApplication(decodeManifestApplication(t, renderManifest(t, source, leakedRuntime)), true); err == nil {
			t.Error("prod accepted the dev fleet-gateway-runtime rule")
		}
		noRuntime := maps.Clone(dev)
		noRuntime["fleet_gateway_runtime_dev"] = nil
		if err := checkManifestApplication(decodeManifestApplication(t, renderManifest(t, source, noRuntime)), false); err == nil {
			t.Error("dev accepted a manifest without the fleet-gateway-runtime rule")
		}
		// Dev without the variable has no prod my-copilot rule, so dev must refuse it too.
		noRule := maps.Clone(dev)
		noRule["my_copilot_inbound_cluster"] = nil
		if err := checkManifestApplication(decodeManifestApplication(t, renderManifest(t, source, noRule)), false); err == nil {
			t.Error("dev accepted a manifest without the prod my-copilot rule")
		}
		wrong := maps.Clone(dev)
		wrong["my_copilot_inbound_cluster"] = "dev-gcp"
		if err := checkManifestApplication(decodeManifestApplication(t, renderManifest(t, source, wrong)), false); err == nil {
			t.Error("dev accepted a cross-cluster rule for another cluster")
		}
		for name, rule := range map[string]string{
			"empty cluster": "          cluster: \"\"\n",
			"cluster key":   "          cluster: dev-gcp\n",
			"namespace":     "        - application: x\n          namespace: dev-gcp\n",
			"other cluster": "        - application: x\n          namespace: copilot\n          cluster: prod-gcp\n",
		} {
			bad := strings.Replace(source, anchor, anchor+rule, 1)
			if err := checkManifestApplication(decodeManifestApplication(t, renderManifest(t, bad, prod)), true); err == nil {
				t.Errorf("prod accepted an inbound rule (%s)", name)
			}
		}
	})
}

func checkManifestApplication(app manifestApplication, prod bool) error {
	ingresses, present := app.Spec.Fields["ingresses"]
	if prod {
		if present {
			return fmt.Errorf("spec.ingresses must be absent in prod")
		}
	} else {
		var urls []string
		if err := ingresses.Decode(&urls); err != nil {
			return fmt.Errorf("decode spec.ingresses: %w", err)
		}
		if len(urls) != 1 || urls[0] != fleetControlDevIngress {
			return fmt.Errorf("spec.ingresses = %q, want [%q]", urls, fleetControlDevIngress)
		}
	}
	// Dev: exactly one rule names another cluster, prod my-copilot (#3321).
	var crossCluster []map[string]string
	for _, rule := range app.Spec.AccessPolicy.Inbound.Rules {
		if _, present := rule["cluster"]; present {
			crossCluster = append(crossCluster, rule)
		}
	}
	if !prod {
		if len(crossCluster) != 1 || crossCluster[0]["application"] != "my-copilot" || crossCluster[0]["namespace"] != "copilot" || crossCluster[0]["cluster"] != "prod-gcp" || len(crossCluster[0]) != 3 {
			return fmt.Errorf("dev must have exactly one cross-cluster inbound rule, my-copilot/copilot/prod-gcp, got %v", crossCluster)
		}
		// Dev: exactly one fleet-gateway-runtime rule, same cluster (#2686).
		var runtimeRules []map[string]string
		for _, rule := range app.Spec.AccessPolicy.Inbound.Rules {
			if rule["application"] == "fleet-gateway-runtime" {
				runtimeRules = append(runtimeRules, rule)
			}
		}
		if len(runtimeRules) != 1 || runtimeRules[0]["namespace"] != "copilot" || len(runtimeRules[0]) != 2 {
			return fmt.Errorf("dev must have exactly one fleet-gateway-runtime inbound rule in copilot, got %v", runtimeRules)
		}
		return nil
	}
	for i, rule := range app.Spec.AccessPolicy.Inbound.Rules {
		if _, present := rule["cluster"]; present {
			return fmt.Errorf("spec.accessPolicy.inbound.rules[%d] has a cluster key in prod", i)
		}
		if rule["application"] == "fleet-gateway-runtime" {
			return fmt.Errorf("spec.accessPolicy.inbound.rules[%d] admits fleet-gateway-runtime in prod (#2686)", i)
		}
		for key, value := range rule {
			if strings.Contains(value, "dev-gcp") {
				return fmt.Errorf("spec.accessPolicy.inbound.rules[%d].%s = %q names dev-gcp in prod", i, key, value)
			}
		}
	}
	return nil
}

func readManifestFile(t *testing.T, name string) []byte {
	t.Helper()
	data, err := fs.ReadFile(os.DirFS(".nais"), name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func readManifestVars(t *testing.T, path string) map[string]any {
	t.Helper()
	vars := map[string]any{}
	if err := yaml.Unmarshal(readManifestFile(t, path), &vars); err != nil {
		t.Fatalf("decode vars %s: %v", path, err)
	}
	// CI supplies the image separately from the vars file.
	vars["image"] = "fleet-control:test"
	return vars
}

// A leading backslash is Handlebars escaping: the action is emitted verbatim.
var manifestAction = regexp.MustCompile(`\\?\{\{[^}\r\n]*\}\}`)

func renderManifest(t *testing.T, source string, vars map[string]any) string {
	t.Helper()
	if strings.Contains(source, "[[") || strings.Contains(source, "]]") {
		t.Fatal("app.yaml contains [[ or ]], which the test renderer would execute as template syntax")
	}
	var translated strings.Builder
	for i, line := range strings.SplitAfter(source, "\n") {
		rest := manifestAction.ReplaceAllString(line, "")
		if strings.Contains(rest, "{{") {
			t.Fatalf("app.yaml:%d: malformed template action", i+1)
		}
		blockLine := false
		rendered := manifestAction.ReplaceAllStringFunc(line, func(action string) string {
			if strings.HasPrefix(action, `\`) {
				return action[1:]
			}
			directive := strings.TrimSpace(action[2 : len(action)-2])
			parts := strings.Fields(directive)
			switch {
			case len(parts) == 2 && (parts[0] == "#if" || parts[0] == "#each"):
				key := parts[1]
				if _, ok := vars[key]; ok {
					blockLine = true
					if parts[0] == "#if" {
						return fmt.Sprintf("[[if index $ %q]]", key)
					}
					return fmt.Sprintf("[[range index $ %q]]", key)
				}
			case directive == "else":
				blockLine = true
				return "[[else]]"
			case directive == "/if" || directive == "/each":
				blockLine = true
				return "[[end]]"
			case directive == "this":
				return "[[.]]"
			case len(parts) == 1:
				if _, ok := vars[directive]; ok {
					return fmt.Sprintf("[[value (index $ %q)]]", directive)
				}
			}
			t.Fatalf("app.yaml:%d: unsupported template action %q", i+1, action)
			return ""
		})
		if blockLine {
			if strings.TrimSpace(rest) != "" {
				t.Fatalf("app.yaml:%d: block directives must be on their own line", i+1)
			}
			rendered = strings.TrimSpace(rendered)
		}
		translated.WriteString(rendered)
	}
	tmpl, err := template.New("app.yaml").Delims("[[", "]]").Funcs(template.FuncMap{
		"value": func(value any) string {
			if value == nil {
				return ""
			}
			return fmt.Sprint(value)
		},
	}).Parse(translated.String())
	if err != nil {
		t.Fatal(err)
	}
	var rendered strings.Builder
	if err := tmpl.Execute(&rendered, vars); err != nil {
		t.Fatal(err)
	}
	return rendered.String()
}

func decodeManifestApplication(t *testing.T, rendered string) manifestApplication {
	t.Helper()
	decoder := yaml.NewDecoder(strings.NewReader(rendered))
	var app manifestApplication
	found := false
	for {
		var doc yaml.Node
		err := decoder.Decode(&doc)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("decode rendered app.yaml: %v", err)
		}
		var header struct{ Kind string }
		if err := doc.Decode(&header); err != nil {
			t.Fatalf("decode manifest kind: %v", err)
		}
		if header.Kind != "Application" {
			continue
		}
		if found {
			t.Fatal("more than one Application in app.yaml")
		}
		if err := doc.Decode(&app); err != nil {
			t.Fatalf("decode Application: %v", err)
		}
		found = true
	}
	if !found {
		t.Fatal("no Application in app.yaml")
	}
	return app
}

func TestProdCallerSwitchIsDevOnlyAndOnePerson(t *testing.T) {
	app := string(readManifestFile(t, "app.yaml"))
	for _, want := range []string{
		"name: FLEET_PROD_CALLER_ROUTES\n      value: \"{{ prod_caller_routes }}\"",
		"name: FLEET_PROD_CALLER_SUBS\n      value: \"{{ prod_caller_subs }}\"",
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.yaml lacks %q", want)
		}
	}
	if strings.Contains(string(readManifestFile(t, "prod-gcp.yaml")), "prod_caller") {
		t.Error("prod-gcp.yaml sets the prod caller switch")
	}
	prodVars := readManifestVars(t, "prod-gcp.yaml")
	for key := range readManifestVars(t, "dev-gcp.yaml") {
		if _, ok := prodVars[key]; !ok {
			prodVars[key] = nil
		}
	}
	prodVars["prod_caller_routes"], prodVars["prod_caller_subs"] = nil, nil
	rendered := renderManifest(t, app, prodVars)
	for _, name := range []string{"FLEET_PROD_CALLER_ROUTES", "FLEET_PROD_CALLER_SUBS"} {
		if n := strings.Count(rendered, "name: "+name+"\n      value: \"\"\n"); n != 1 {
			t.Errorf("prod renders %s with an empty value %d times, want 1", name, n)
		}
		if n := strings.Count(rendered, "name: "+name); n != 1 {
			t.Errorf("prod renders %s %d times, want 1", name, n)
		}
	}
	dev := readManifestVars(t, "dev-gcp.yaml")
	if dev["prod_caller_routes"] != "v1-servers" {
		t.Errorf("prod_caller_routes = %v", dev["prod_caller_routes"])
	}
	if s, _ := dev["prod_caller_subs"].(string); !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(s) {
		t.Errorf("prod_caller_subs must be exactly one lowercase sha256 hex, got %q", s)
	}
}

func TestGitHubOrgIDFailsClosed(t *testing.T) {
	for v, want := range map[string]int64{"": 0, "42": 42} {
		if got, err := githubOrgID(v); err != nil || got != want {
			t.Errorf("%q: got %d, %v", v, got, err)
		}
	}
	for _, v := range []string{"abc", "0", "-1"} {
		if _, err := githubOrgID(v); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
}

func TestGitHubOrgIDSetInEveryEnv(t *testing.T) {
	if !strings.Contains(string(readManifestFile(t, "app.yaml")), "name: FLEET_GITHUB_ORG_ID\n      value: \"11848947\"\n") {
		t.Error("app.yaml must set FLEET_GITHUB_ORG_ID to navikt's org id 11848947 for dev and prod")
	}
}

func TestOperatorGroupRendersInDevAndProd(t *testing.T) {
	app := string(readManifestFile(t, "app.yaml"))
	const group = "f59c8c77-7b73-4753-890a-2b483a07d18a"
	devVars := readManifestVars(t, "dev-gcp.yaml")
	prodVars := readManifestVars(t, "prod-gcp.yaml")
	for key := range devVars {
		if _, ok := prodVars[key]; !ok {
			prodVars[key] = nil
		}
	}
	for env, vars := range map[string]map[string]any{"dev": devVars, "prod": prodVars} {
		if got := vars["operator_group_id"]; got != group {
			t.Errorf("%s operator_group_id = %v, want team copilot's group", env, got)
		}
		out := renderManifest(t, app, vars)
		for _, want := range []string{"claims:", "- id: " + group, "name: FLEET_CONTROL_OPERATOR_GROUP_ID\n      value: \"" + group + "\""} {
			if !strings.Contains(out, want) {
				t.Errorf("%s renders without %q", env, want)
			}
		}
	}
}

// fleet-ci stays dev-only until «Klar for fleet-ci i prod» (M4 in the whole-path review).
func TestFleetCIIsDevOnly(t *testing.T) {
	for key := range readManifestVars(t, "prod-gcp.yaml") {
		if strings.HasPrefix(strings.ToLower(key), "fleet_ci_") {
			t.Errorf("prod-gcp.yaml sets %s", key)
		}
	}
	prodVars := readManifestVars(t, "prod-gcp.yaml")
	for key := range readManifestVars(t, "dev-gcp.yaml") {
		if _, ok := prodVars[key]; !ok {
			prodVars[key] = nil
		}
	}
	rendered := renderManifest(t, string(readManifestFile(t, "app.yaml")), prodVars)
	if strings.Contains(rendered, "FLEET_CI_") {
		t.Error("prod manifest renders a FLEET_CI_* variable")
	}
	for i, rule := range decodeManifestApplication(t, rendered).Spec.AccessPolicy.Inbound.Rules {
		if rule["application"] == "fleet-ci" {
			t.Errorf("prod inbound rule %d admits fleet-ci", i)
		}
	}
}

// The dev smoke's flag and inbound rule exist in dev only. Prod may not even name fleet_smoke, with any value.
func TestFleetSmokeAbsentInProd(t *testing.T) {
	source := string(readManifestFile(t, "app.yaml"))
	dev, prod := readManifestVars(t, "dev-gcp.yaml"), readManifestVars(t, "prod-gcp.yaml")
	if _, ok := prod["fleet_smoke"]; ok {
		t.Fatal("prod-gcp.yaml must not name fleet_smoke, with any value")
	}
	// On in dev: the fleet-smoke Naisjob (.nais/smoke.yaml) exists.
	if v, ok := dev["fleet_smoke"]; !ok || v != true {
		t.Errorf("dev-gcp.yaml fleet_smoke = %v, want true", v)
	}
	for k := range dev {
		if _, ok := prod[k]; !ok {
			prod[k] = nil
		}
	}
	on := maps.Clone(dev)
	on["fleet_smoke"] = true
	devOut, prodOut := renderManifest(t, source, on), renderManifest(t, source, prod)
	for _, s := range []string{"FLEET_SMOKE_ENABLED", "application: fleet-smoke", "alert: FleetSmokeFailed"} {
		if !strings.Contains(devOut, s) {
			t.Errorf("dev manifest lacks %q", s)
		}
		if strings.Contains(prodOut, s) {
			t.Errorf("prod manifest has %q", s)
		}
	}
	// The flag value fleet-control accepts is exactly "true".
	if !strings.Contains(devOut, "- name: FLEET_SMOKE_ENABLED\n      value: \"true\"\n") {
		t.Error(`dev manifest must set FLEET_SMOKE_ENABLED to exactly "true"`)
	}
}

// The fleet-smoke Naisjob: the fixed name fleet-control admits, fleet-control's tenant and Texas target.
func TestFleetSmokeJob(t *testing.T) {
	job := string(readManifestFile(t, "smoke.yaml"))
	for _, want := range []string{"kind: Naisjob", "  name: fleet-smoke\n", "      tenant: nav.no\n", "value: dev-gcp:copilot:fleet-control\n", "- application: fleet-control\n"} {
		if !strings.Contains(job, want) {
			t.Errorf("smoke.yaml lacks %q", want)
		}
	}
	if !strings.Contains(string(readManifestFile(t, "app.yaml")), "      tenant: nav.no\n") {
		t.Error("app.yaml: fleet-control is no longer in tenant nav.no; move fleet-smoke with it")
	}
}

// Dev runs two replicas so the multi-replica paths (SKIP LOCKED sweeps, jti, notices) are exercised before prod.
func TestDevRunsTwoReplicas(t *testing.T) {
	dev := readManifestVars(t, "dev-gcp.yaml")
	if got := fmt.Sprint(dev["replicas_min"]); got != "2" {
		t.Fatalf("dev replicas_min = %s, want 2", got)
	}
}
