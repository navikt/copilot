package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const (
	smokeID  = "6666abcd-6666-4666-8666-66666666abcd"
	smokeOid = "77777777-7777-4777-8777-777777777777"
)

func smokeApps(entries ...string) string { return "[" + strings.Join(entries, ",") + "]" }

func smokeEntry(name, id string) string { return `{"name":"` + name + `","clientId":"` + id + `"}` }

// Guard 1: only the exact value "true" turns the smoke on; anything else is off, not an error.
func TestSmokeFlagValues(t *testing.T) {
	t.Setenv("NAIS_CLUSTER_NAME", "dev-gcp")
	t.Setenv("AZURE_APP_PRE_AUTHORIZED_APPS", smokeApps(smokeEntry(SmokeName, smokeID)))
	for _, v := range []string{"", "false", "TRUE", "True", " true", "true ", "1", "yes", "on"} {
		t.Setenv("FLEET_SMOKE_ENABLED", v)
		if id, err := SmokeClientIDFromEnv(); id != "" || err != nil {
			t.Errorf("flag %q: got %q, %v; want off", v, id, err)
		}
	}
	t.Setenv("FLEET_SMOKE_ENABLED", "true")
	if id, err := SmokeClientIDFromEnv(); id != smokeID || err != nil {
		t.Fatalf("flag true: got %q, %v", id, err)
	}
}

// Guard 2: the flag outside exactly dev-gcp refuses startup.
func TestSmokeFlagRefusedOutsideDev(t *testing.T) {
	t.Setenv("FLEET_SMOKE_ENABLED", "true")
	t.Setenv("AZURE_APP_PRE_AUTHORIZED_APPS", smokeApps(smokeEntry(SmokeName, smokeID)))
	for _, c := range []string{"prod-gcp", "", "dev-fss", "dev", "DEV-GCP", "dev-gcp "} {
		t.Setenv("NAIS_CLUSTER_NAME", c)
		if _, err := SmokeClientIDFromEnv(); err == nil {
			t.Errorf("cluster %q: started", c)
		}
	}
}

// Guard 3: the client id comes from AZURE_APP_PRE_AUTHORIZED_APPS, exactly one entry, a lowercase UUID.
func TestSmokeClientFromPreAuthorized(t *testing.T) {
	t.Setenv("FLEET_SMOKE_ENABLED", "true")
	t.Setenv("NAIS_CLUSTER_NAME", "dev-gcp")
	t.Setenv("FLEET_SMOKE_CLIENT_ID", smokeID) // a free env variable is never read
	for name, apps := range map[string]string{
		"unset":         "",
		"invalid json":  "{not json",
		"missing":       smokeApps(smokeEntry("dev-gcp:copilot:my-copilot", smokeID)),
		"duplicate":     smokeApps(smokeEntry(SmokeName, smokeID), smokeEntry(SmokeName, smokeID)),
		"two ids":       smokeApps(smokeEntry(SmokeName, smokeID), smokeEntry(SmokeName, smokeOid)),
		"not uuid":      smokeApps(smokeEntry(SmokeName, "fleet-smoke")),
		"uppercase":     smokeApps(smokeEntry(SmokeName, strings.ToUpper("abcdef66-6666-4666-8666-666666666666"))),
		"padded":        smokeApps(smokeEntry(SmokeName, " "+smokeID)),
		"other cluster": smokeApps(smokeEntry("prod-gcp:copilot:fleet-smoke", smokeID)),
	} {
		t.Setenv("AZURE_APP_PRE_AUTHORIZED_APPS", apps)
		if id, err := SmokeClientIDFromEnv(); err == nil {
			t.Errorf("%s: started with %q", name, id)
		}
	}
}

// The smoke is an app token whose azp is exactly the smoke client. A person token from the same client never is.
func TestSmokeTokenExact(t *testing.T) {
	a := testAuthz(t)
	app := func(azp, oid string) string {
		return `claims:{"idtyp":"app","azp":"` + azp + `","oid":"` + oid + `"}`
	}
	if oid, err := a.Smoke(context.Background(), "Bearer "+app(smokeID, smokeOid), smokeID); err != nil || oid != smokeOid {
		t.Fatalf("smoke token: %q, %v", oid, err)
	}
	for name, tok := range map[string]string{
		"other app":          app(registryID, smokeOid),
		"uppercase azp":      app(strings.ToUpper(smokeID), smokeOid),
		"padded azp":         app(smokeID+" ", smokeOid),
		"no oid":             app(smokeID, ""),
		"bad oid":            app(smokeID, "not-a-uuid"),
		"person, no idtyp":   `claims:{"azp":"` + smokeID + `","oid":"` + smokeOid + `","NAVident":"A111111","tid":"` + testTenant + `"}`,
		"person, idtyp user": `claims:{"idtyp":"user","azp":"` + smokeID + `","oid":"` + smokeOid + `","NAVident":"A111111"}`,
	} {
		if _, err := a.Smoke(context.Background(), "Bearer "+tok, smokeID); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("%s: %v, want ErrUnauthorized", name, err)
		}
	}
	if _, err := a.Smoke(context.Background(), "Bearer "+app(smokeID, smokeOid), ""); !errors.Is(err, ErrUnauthorized) {
		t.Error("smoke off still admitted the smoke token")
	}
	// The smoke token never passes the person guards.
	if _, _, err := a.checkUser(&TokenClaims{Idtyp: "app", Azp: smokeID, Oid: smokeOid}, smokeID, false); err == nil {
		t.Error("checkUser admitted the smoke token")
	}
	if _, _, _, err := a.Operator(context.Background(), "Bearer "+app(smokeID, smokeOid), smokeID, "g"); err == nil {
		t.Error("Operator admitted the smoke token")
	}
}
