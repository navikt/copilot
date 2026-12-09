package api

import (
	"net/http"
	"strings"
	"testing"
)

// Klarkriterium 21, guard: an app with a person's token cannot start an agentøkt on an Autonomous
// profile. Red when the order path drops the `b != nil` check for Autonomous.
func TestRealPostgresAutonomousViaPersonTokenRefused(t *testing.T) {
	e := sessEnv(t)
	autonomousProfile(t, e, "lag", "")
	// A binding that still names the profile from before it became Autonomous.
	e.exec(`UPDATE workload_binding_generations SET spec = jsonb_set(spec, '{profileRef,name}', '"lag"')`)
	rec := do(t, e.h, http.MethodPost, sessBase, delegated("A111111"), sessionJSON("a1", "lag", ""))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), ReasonPrincipalMismatch) {
		t.Errorf("create on Autonomous through an app = %d %s, want 403 %s", rec.Code, rec.Body, ReasonPrincipalMismatch)
	}
}

// Klarkriterium 21, guard: only a Delegated workload binding lets an app order with a person's token.
// Red when liveBindingSQL drops `w.principal = 'Delegated'`.
func TestRealPostgresAutonomousBindingNotUsedForPersonToken(t *testing.T) {
	e := sessEnv(t)
	e.exec(`UPDATE workload_binding_workloads SET principal = 'Autonomous'`)
	if rec := do(t, e.h, http.MethodPost, sessBase, delegated("A111111"), sessionJSON("b1", "studio", "")); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), ReasonUnknownClient) {
		t.Errorf("create through an Autonomous binding = %d %s, want 401 %s", rec.Code, rec.Body, ReasonUnknownClient)
	}
}
