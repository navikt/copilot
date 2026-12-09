package main

import (
	"io"
	"os"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type routeMatcher struct {
	Name      string
	MatchType string `yaml:"matchType"`
	Value     string
}

func (m routeMatcher) matches(labels map[string]string) bool {
	v := labels[m.Name]
	switch m.MatchType {
	case "=":
		return v == m.Value
	case "!=":
		return v != m.Value
	case "=~":
		return regexp.MustCompile("^(?:" + m.Value + ")$").MatchString(v)
	case "!~":
		return !regexp.MustCompile("^(?:" + m.Value + ")$").MatchString(v)
	}
	return false
}

func routeMatches(matchers []routeMatcher, labels map[string]string) bool {
	for _, m := range matchers {
		if !m.matches(labels) {
			return false
		}
	}
	return true
}

type renderedAlerts struct {
	alerts   map[string]map[string]string
	exprs    map[string]string
	matchers []routeMatcher
	slack    map[string]string
}

func decodeAlertRouting(t *testing.T, rendered string) renderedAlerts {
	t.Helper()
	out := renderedAlerts{alerts: map[string]map[string]string{}, exprs: map[string]string{}}
	decoder := yaml.NewDecoder(strings.NewReader(rendered))
	amcs := 0
	for {
		var doc struct {
			Kind     string
			Metadata struct{ Name string }
			Spec     struct {
				Groups []struct {
					Rules []struct {
						Alert  string
						Expr   string
						Labels map[string]string
					}
				}
				Receivers []struct {
					Name         string
					SlackConfigs []struct {
						APIURL struct {
							Name string
							Key  string
						} `yaml:"apiURL"`
						SendResolved bool `yaml:"sendResolved"`
						Channel      string
						Title        string
						Text         string
						Color        string
					} `yaml:"slackConfigs"`
				}
				Route struct {
					Receiver string
					Matchers []routeMatcher
				}
			}
		}
		err := decoder.Decode(&doc)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("decode rendered app.yaml: %v", err)
		}
		switch doc.Kind {
		case "PrometheusRule":
			for _, g := range doc.Spec.Groups {
				for _, r := range g.Rules {
					out.alerts[r.Alert] = r.Labels
					out.exprs[r.Alert] = strings.TrimSpace(r.Expr)
				}
			}
		case "AlertmanagerConfig":
			amcs++
			if doc.Metadata.Name != "fleet-control-slack" || doc.Spec.Route.Receiver != "fleet-control-slack" || len(doc.Spec.Receivers) != 1 || len(doc.Spec.Receivers[0].SlackConfigs) != 1 {
				t.Fatalf("unexpected AlertmanagerConfig %q", doc.Metadata.Name)
			}
			if doc.Spec.Receivers[0].Name != doc.Spec.Route.Receiver {
				t.Fatalf("route receiver %q is not the declared receiver %q", doc.Spec.Route.Receiver, doc.Spec.Receivers[0].Name)
			}
			sc := doc.Spec.Receivers[0].SlackConfigs[0]
			if sc.APIURL.Name != "slack-webhook" || sc.APIURL.Key != "apiUrl" {
				t.Fatalf("slack apiURL = %+v, want secret slack-webhook key apiUrl", sc.APIURL)
			}
			if !sc.SendResolved {
				t.Fatal("sendResolved must be true")
			}
			out.matchers = doc.Spec.Route.Matchers
			out.slack = map[string]string{"channel": sc.Channel, "title": sc.Title, "text": sc.Text, "color": sc.Color}
		}
	}
	if amcs != 1 {
		t.Fatalf("want one AlertmanagerConfig, got %d", amcs)
	}
	return out
}

func TestEveryFleetControlAlertRoutesToSlack(t *testing.T) {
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
	}{{"dev-gcp", dev}, {"prod-gcp", prod}} {
		for _, nodstopp := range []bool{false, true} {
			vars := map[string]any{}
			for k, v := range env.vars {
				vars[k] = v
			}
			vars["nodstopp"] = nodstopp
			r := decodeAlertRouting(t, renderManifest(t, source, vars))
			if len(r.alerts) == 0 {
				t.Fatalf("%s: no alerts rendered", env.name)
			}
			// String check, not promtool: the repo has no promtool.
			const auditExpr = `sum(increase(fleet_control_audit_write_failures_total{namespace="copilot"}[10m])) > 0`
			if got, ok := r.exprs["FleetControlAuditWriteFailing"]; !ok || got != auditExpr {
				t.Errorf("%s nodstopp=%v: FleetControlAuditWriteFailing expr = %q (present %v), want %q", env.name, nodstopp, got, ok, auditExpr)
			}
			const pgExpr = `up{namespace="copilot", pod=~"pg-fleet-control-.*"} == 0
or absent(up{namespace="copilot", pod=~"pg-fleet-control-.*"})`
			if got, ok := r.exprs["FleetControlPostgresUnscraped"]; !ok || got != pgExpr {
				t.Errorf("%s nodstopp=%v: FleetControlPostgresUnscraped expr = %q (present %v), want %q", env.name, nodstopp, got, ok, pgExpr)
			}
			if nodstopp && r.alerts["FleetNodstoppSignal"] == nil {
				t.Fatalf("%s: nodstopp alerts not rendered", env.name)
			}
			for name, labels := range r.alerts {
				if !routeMatches(r.matchers, labels) {
					t.Errorf("%s nodstopp=%v: %s labels %v do not match fleet-control-slack", env.name, nodstopp, name, labels)
				}
			}
			for k, tmpl := range map[string]string{"title": "slack.title", "text": "slack.text", "color": "slack.color"} {
				if want := `{{ template "` + tmpl + `" . }}`; r.slack[k] != want {
					t.Errorf("%s: slack %s = %q, want %q", env.name, k, r.slack[k], want)
				}
			}
			if r.slack["channel"] != "#github-copilot-alerts" {
				t.Errorf("%s: channel = %q", env.name, r.slack["channel"])
			}
			base := map[string]string{"namespace": "copilot", "alert_type": "custom", "severity": "warning"}
			with := func(k, v string) map[string]string {
				m := map[string]string{k: v}
				for bk, bv := range base {
					if bk != k {
						m[bk] = bv
					}
				}
				if _, ok := m["app"]; !ok {
					m["app"] = "fleet-control"
				}
				return m
			}
			if !routeMatches(r.matchers, with("app", "fleet-ci")) {
				t.Errorf("%s: fleet-ci custom alerts do not match", env.name)
			}
			for desc, labels := range map[string]map[string]string{
				"fleet-gateway":      with("app", "fleet-gateway"),
				"fleet-control-x":    with("app", "fleet-control-x"),
				"Nais default route": with("alert_type", "default"),
				"other namespace":    with("namespace", "other"),
				"no alert_type":      {"namespace": "copilot", "app": "fleet-control"},
			} {
				if routeMatches(r.matchers, labels) {
					t.Errorf("%s: %s alert %v matches fleet-control-slack", env.name, desc, labels)
				}
			}
		}
	}
}

// fleet-gateway-slack owns fleet-gateway's alerts; matching them here would post twice.
func TestFleetGatewayAlertsDoNotRouteHere(t *testing.T) {
	source := string(readManifestFile(t, "app.yaml"))
	vars := readManifestVars(t, "dev-gcp.yaml")
	for key := range readManifestVars(t, "prod-gcp.yaml") {
		if _, ok := vars[key]; !ok {
			vars[key] = nil
		}
	}
	vars["nodstopp"] = false
	r := decodeAlertRouting(t, renderManifest(t, source, vars))
	gateway, err := os.ReadFile("../fleet-gateway/.nais/app.yaml")
	if err != nil {
		t.Fatal(err)
	}
	apps := regexp.MustCompile(`(?m)^\s+alert_type: custom\n\s+app: (\S+)$`).FindAllStringSubmatch(string(gateway), -1)
	if len(apps) == 0 {
		t.Fatal("found no custom alerts in fleet-gateway's app.yaml")
	}
	for _, m := range apps {
		labels := map[string]string{"namespace": "copilot", "alert_type": "custom", "app": m[1]}
		if routeMatches(r.matchers, labels) {
			t.Errorf("fleet-gateway alert labels %v match fleet-control-slack", labels)
		}
	}
}
