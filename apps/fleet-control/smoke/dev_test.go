package smoke

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

const smokeTeam = "smoke-fleet"

// TestDevSmoke is the fleet-smoke Naisjob's run against fleet-control in dev-gcp. It takes an app token
// from Texas and acts only in team smoke-fleet. Opt in with FLEET_SMOKE_DEV_URL (the API base URL).
func TestDevSmoke(t *testing.T) {
	base := os.Getenv("FLEET_SMOKE_DEV_URL")
	if base == "" {
		t.Skip("FLEET_SMOKE_DEV_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	// Cleanup, not defer: devFlow's cleanup releases Pause with ctx, and cleanups run last in, first out.
	t.Cleanup(cancel)
	tok := texasToken(ctx, t, os.Getenv("NAIS_TOKEN_ENDPOINT"), os.Getenv("FLEET_SMOKE_TARGET"))
	devFlow(client{t: t, ctx: ctx, base: strings.TrimSuffix(base, "/") + apis}, tok, runID(os.Getenv("FLEET_SMOKE_RUN")))
}

// runID turns the pod name (fleet-smoke-29012345-abcde) into a resource-name-safe id; without one, the time.
func runID(s string) string {
	s = strings.TrimPrefix(strings.ToLower(s), "fleet-smoke-")
	if s = regexp.MustCompile(`[^a-z0-9-]`).ReplaceAllString(s, ""); s == "" {
		s = fmt.Sprint(time.Now().Unix())
	}
	return s[:min(len(s), 30)]
}

func texasToken(ctx context.Context, t *testing.T, endpoint, target string) string {
	t.Helper()
	if endpoint == "" || target == "" {
		t.Fatal("NAIS_TOKEN_ENDPOINT and FLEET_SMOKE_TARGET are required")
	}
	body, _ := json.Marshal(map[string]string{"identity_provider": "entra_id", "target": target})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // Texas sidecar from the Nais env
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		AccessToken string `json:"access_token"` //nolint:gosec // never logged
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.AccessToken == "" {
		t.Fatalf("Texas token: status %d: %v", resp.StatusCode, err)
	}
	return out.AccessToken
}

// devFlow is what the smoke does in dev: reads, a server draft, and Pause for its own team on and off.
// TestSmoke runs it against fleet-control in Docker, so CI catches a flow that dev would refuse.
func devFlow(c client, tok, run string) {
	t := c.t
	ns := "/namespaces/" + smokeTeam
	var me struct {
		Teams []string `json:"teams"`
	}
	c.decode(c.want(200, "GET", "/whoami", tok, ""), &me)
	if len(me.Teams) != 1 || me.Teams[0] != smokeTeam {
		t.Fatalf("whoami teams = %v, want [%s]", me.Teams, smokeTeam)
	}
	c.want(200, "GET", "/", tok, "")
	c.want(200, "GET", ns+"/agentprofiles", tok, "")
	// Outside smoke-fleet and cluster-wide: refused.
	c.want(403, "GET", "/namespaces/copilot/mcpservers", tok, "")
	// Read-only: a regression must not let the hourly run pause every team in dev.
	c.want(403, "GET", "/killswitches", tok, "")
	// Before the server draft: its cleanup then also releases a switch an earlier, interrupted run left on.
	pauseDrill(c, tok, run)

	// One server draft with a fixed name, reused every run: fleet-control cannot revoke or delete a server
	// that was never published, so a name per run would leave a draft behind each hour.
	const name = "smoke-server"
	srv := func(rv string) string {
		return fmt.Sprintf(`{"apiVersion":"fleet.nav.no/v1alpha1","kind":"MCPServer","metadata":{"name":%q,"namespace":%q,"resourceVersion":%q},
		"spec":{"dataCategory":"Intern","defaultRisk":"read","upstream":{"app":"svc","url":"http://svc.%s/mcp"},"allowedTools":["les"]}}`, name, smokeTeam, rv, smokeTeam)
	}
	if status(c, tok, ns+"/mcpservers/"+name) == http.StatusNotFound {
		// F181: the platform team approves; the smoke stops at waiting for approval.
		c.header(c.want(201, "POST", ns+"/mcpservers", tok, srv("")), "Fleet-Requires-Approval", "true")
	}
	var cur struct {
		Metadata struct{ ResourceVersion string }
	}
	c.decode(c.want(200, "GET", ns+"/mcpservers/"+name, tok, ""), &cur)
	c.want(200, "PUT", ns+"/mcpservers/"+name, tok, srv(cur.Metadata.ResourceVersion))

}

// drillSwitch is the only switch the drill touches. TestDrillScope fails if it ever names ci or global.
const drillSwitch = "/namespaces/" + smokeTeam + "/killswitches/team"

// pauseDrill engages Pause on team:smoke-fleet, checks it holds, releases it and checks the release.
// The smoke may not start agentøkter, so "holds" is the switch's own status, not a refused kjøring.
func pauseDrill(c client, tok, run string) {
	t := c.t
	// Its own context, registered before engage: a failed, panicking or timed-out run still releases Pause.
	// A failed release fails the job, which raises FleetSmokeFailed.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		rc := c
		rc.ctx = ctx
		rc.want(200, "POST", drillSwitch+"/release", tok, `{"reason":"fleet-smoke-drill done"}`)
	})
	engaged := func(want bool) {
		t.Helper()
		var ks struct{ Status struct{ Engaged *bool } }
		c.decode(c.want(200, "GET", drillSwitch, tok, ""), &ks)
		if ks.Status.Engaged == nil || *ks.Status.Engaged != want {
			t.Fatalf("Pause for %s engaged = %v, want %v", smokeTeam, ks.Status.Engaged, want)
		}
	}
	c.want(200, "POST", drillSwitch+"/engage", tok, `{"reason":"fleet-smoke-drill `+run+`"}`)
	engaged(true)
	c.want(200, "POST", drillSwitch+"/release", tok, `{"reason":"fleet-smoke-drill `+run+` done"}`)
	engaged(false)
}

// status is the HTTP status of a GET.
func status(c client, tok, path string) int {
	req, _ := http.NewRequestWithContext(c.ctx, http.MethodGet, c.base+path, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // fleet-control base URL from the test
	if err != nil {
		c.t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}
