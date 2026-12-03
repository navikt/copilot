package auth

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestTeamsFromEnv(t *testing.T) {
	if err := os.Unsetenv("NAIS_CLUSTER_NAME"); err != nil {
		t.Fatal(err)
	}
	// Emails are compared trimmed and case-insensitively.
	t.Setenv("NAIS_SERVICE_ACCOUNT_TOKEN_PATH", "")
	t.Setenv("FLEET_CONTROL_STATIC_TEAMS", `{"team-a":[" Kari.Nordmann@Example.com "],"team-b":["kari.nordmann@example.com"]}`)
	if d, err := TeamsFromEnv(""); err != nil {
		t.Fatal(err)
	} else if ok, _ := d.IsMember(context.Background(), "team-a", "KARI.nordmann@example.COM"); !ok {
		t.Error("want member")
	} else if ok, _ := d.IsMember(context.Background(), "team-a", ""); ok {
		t.Error("empty email must not be a member")
	} else if list, _ := d.Teams(context.Background(), "kari.nordmann@example.com"); strings.Join(list, ",") != "team-a,team-b" {
		t.Errorf("teams: %v", list)
	}
	ident, list, err := resolvePerson(context.Background(), testAuthz(t), "Bearer "+userTok("A111111"), adminID, testTeams)
	if err != nil || ident != "A111111" || strings.Join(list, ",") != "team-a" {
		t.Errorf("resolvePerson: %q %v %v", ident, list, err)
	}
	if _, _, err = resolvePerson(context.Background(), testAuthz(t), "Bearer "+adminID, adminID, testTeams); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("resolvePerson with an app token: %v", err)
	}
	// A mixed-case preferred_username in the token resolves to its teams.
	_, list, err = resolvePerson(context.Background(), testAuthz(t), "Bearer "+userTok("A111111")+":Kari.Nordmann@Example.com", adminID, staticTeams{"team-a": {"kari.nordmann@example.com"}})
	if err != nil || strings.Join(list, ",") != "team-a" {
		t.Errorf("resolvePerson by email: %v %v", list, err)
	}
	// No preferred_username: refused, not resolved to an empty team list.
	if _, _, err = resolvePerson(context.Background(), testAuthz(t), "Bearer "+userTok("A111111")+":", adminID, testTeams); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("resolvePerson without preferred_username: %v", err)
	}
	for _, bad := range []string{`{"Team":["a@example.com"]}`, `{"team-a":["x"]}`, `{"team-a":["@example.com"]}`, `[]`} {
		t.Setenv("FLEET_CONTROL_STATIC_TEAMS", bad)
		if _, err := TeamsFromEnv(""); err == nil {
			t.Errorf("%s: want error", bad)
		}
	}
}

func TestTeamsFromEnvRejectsStaticTeamsInCluster(t *testing.T) {
	if err := os.Unsetenv("NAIS_CLUSTER_NAME"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_CONTROL_STATIC_TEAMS", `{"team-a":["a@nav.no"]}`)
	for _, path := range []string{"", "/var/run/token"} {
		t.Setenv("NAIS_SERVICE_ACCOUNT_TOKEN_PATH", path)
		for _, cluster := range []string{"dev-gcp", "prod-gcp", "prod-fss", "management", "dev"} {
			if d, err := TeamsFromEnv(cluster); err == nil || d != nil {
				t.Errorf("cluster %q with token path %q: got %T, %v; want startup error", cluster, path, d, err)
			}
		}
	}
	t.Setenv("FLEET_CONTROL_STATIC_TEAMS", "")
	if _, err := TeamsFromEnv("dev-gcp"); err == nil {
		t.Error("empty static teams variable in dev-gcp: want startup error")
	}
	// Nais sets the cluster name; an explicitly empty value must not read as a local run.
	t.Setenv("NAIS_CLUSTER_NAME", "")
	t.Setenv("FLEET_CONTROL_STATIC_TEAMS", `{"team-a":["a@nav.no"]}`)
	if _, err := TeamsFromEnv(""); err == nil {
		t.Error("empty NAIS_CLUSTER_NAME with static teams: want startup error")
	}
}

const adminID = "44444444-4444-4444-4444-444444444444"

var testTeams = staticTeams{"team-a": {"A111111", "A222222"}, "team-b": {"B111111"}}

func userTok(ident string) string { return "user:" + adminID + ":" + ident }
