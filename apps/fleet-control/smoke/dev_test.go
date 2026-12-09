package smoke

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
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
	defer cancel()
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

// devFlow is what the smoke does in dev: reads, a server draft, Pause for its own team, and cleanup.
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
	c.want(403, "POST", "/killswitches/global/engage", tok, `{"reason":"smoke"}`)

	// Cleanup first: what an earlier run left behind (a crash skips its cleanup), then this run's, even on failure.
	var list struct {
		Items []struct {
			Metadata struct{ Name string }
			Status   struct {
				Conditions []struct{ Type, Status string }
			}
		}
	}
	c.decode(c.want(200, "GET", ns+"/mcpservers", tok, ""), &list)
	for _, it := range list.Items {
		revoked := slices.ContainsFunc(it.Status.Conditions, func(c struct{ Type, Status string }) bool { return c.Type == "Revoked" && c.Status == "True" })
		if strings.HasPrefix(it.Metadata.Name, "smoke-") && !revoked {
			revoke(c, tok, it.Metadata.Name)
		}
	}
	name := "smoke-" + run
	t.Cleanup(func() {
		revoke(c, tok, name)
		c.want(200, "POST", ns+"/killswitches/team/release", tok, `{"reason":"smoke done"}`)
	})

	srv := fmt.Sprintf(`{"apiVersion":"fleet.nav.no/v1alpha1","kind":"MCPServer","metadata":{"name":%q,"namespace":%q},
		"spec":{"dataCategory":"Intern","defaultRisk":"read","upstream":{"app":"svc","url":"http://svc.%s/mcp"},"allowedTools":["les"]}}`, name, smokeTeam, smokeTeam)
	resp := c.want(201, "POST", ns+"/mcpservers", tok, srv)
	// F181: the platform team approves; the smoke stops at waiting for approval.
	c.header(resp, "Fleet-Requires-Approval", "true")
	c.want(200, "GET", ns+"/mcpservers/"+name, tok, "")

	var ks struct{ Status struct{ Engaged bool } }
	c.decode(c.want(200, "POST", ns+"/killswitches/team/engage", tok, `{"reason":"smoke `+run+`"}`), &ks)
	if !ks.Status.Engaged {
		t.Errorf("Pause for %s not engaged", smokeTeam)
	}
}

// revoke revokes a smoke server; 404 means there is nothing to clean up.
func revoke(c client, tok, name string) {
	req, _ := http.NewRequestWithContext(c.ctx, http.MethodPost, c.base+"/namespaces/"+smokeTeam+"/mcpservers/"+name+"/revocation", strings.NewReader(`{"reason":"smoke cleanup"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // fleet-control base URL from the test
	if err != nil {
		c.t.Errorf("revoke %s: %v", name, err)
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		c.t.Errorf("revoke %s: %d", name, resp.StatusCode)
	}
}
