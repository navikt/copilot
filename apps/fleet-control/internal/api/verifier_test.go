package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/navikt/copilot/fleet-control/internal/canon"
)

// Every order looks the app up in AZURE_APP_PRE_AUTHORIZED_APPS (00 del 9 S6):
// no entry refuses, an entry verifies and publishes the id in the order's
// transaction, and removing it refuses the next order.
func (e *apisEnv) exec(sql string) {
	e.t.Helper()
	if _, err := e.db.pool.Exec(context.Background(), sql); err != nil {
		e.t.Fatal(err)
	}
}

func TestRealPostgresOrderResolvesIdentity(t *testing.T) {
	e := newApisEnv(t)
	ctx := context.Background()
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	e.exec(`UPDATE agent_profile_resources SET published_client_id = NULL`)
	// An unverified generation first; a verified one keeps its client id (#3715).
	e.exec(`ALTER TABLE agent_profile_generations DISABLE TRIGGER agent_profile_client_fixed; UPDATE agent_profile_generations SET identity_verified_at = NULL; ALTER TABLE agent_profile_generations ENABLE TRIGGER agent_profile_client_fixed`)
	e.exec(`UPDATE agent_profile_generations SET entra_client_id = NULL, identity_issuer = NULL, identity_subject = NULL`)
	const app = "dev-gcp:team-a:studio-api"
	orders := nsBase + "team-a/agentjobs"

	e.apps.set(app, "", nil)
	e.wantReason(403, ReasonAppNotPreAuthorized, "POST", orders, person("A111111"), jobJSON("team-a", "before", studioRef))

	e.apps.set(app, appClientID, nil)
	e.want(201, "POST", orders, person("A111111"), jobJSON("team-a", "after", studioRef))
	var verified bool
	var published string
	if err := e.db.pool.QueryRow(ctx, `SELECT g.identity_verified_at IS NOT NULL AND g.entra_client_id::text = $1 AND g.identity_subject = $1, COALESCE(r.published_client_id::text, '')
		FROM agent_profile_generations g JOIN agent_profile_resources r USING (namespace, name)`, appClientID).Scan(&verified, &published); err != nil || !verified || published != appClientID {
		t.Fatalf("order did not verify the profile: verified %v published %q %v", verified, published, err)
	}

	e.apps.set(app, "", nil)
	e.wantReason(403, ReasonAppNotPreAuthorized, "POST", orders, person("A111111"), jobJSON("team-a", "removed", studioRef))

	e.apps.set(app, appClientID, errors.New("AZURE_APP_PRE_AUTHORIZED_APPS is not set"))
	e.wantReason(503, ReasonIdentityLookupFailed, "POST", orders, person("A111111"), jobJSON("team-a", "unset", studioRef))
}

// A delegated app can place the first order on a profile no order has
// verified, and a token whose client is not the app's resolved id is refused.
func TestRealPostgresDelegatedOrderResolvesIdentity(t *testing.T) {
	e := newApisEnv(t)
	liveProfile(t, e.db, "team-a", "studio", appClientID, "Read")
	e.exec(`UPDATE agent_profile_resources SET published_client_id = NULL`)
	// An unverified generation first; a verified one keeps its client id (#3715).
	e.exec(`ALTER TABLE agent_profile_generations DISABLE TRIGGER agent_profile_client_fixed; UPDATE agent_profile_generations SET identity_verified_at = NULL; ALTER TABLE agent_profile_generations ENABLE TRIGGER agent_profile_client_fixed`)
	e.exec(`UPDATE agent_profile_generations SET entra_client_id = NULL, identity_issuer = NULL, identity_subject = NULL`)
	orders := nsBase + "team-a/agentjobs"
	e.want(201, "POST", orders, delegated("A333333"), jobJSON("team-a", "first", ""))

	const rotated = "66666666-6666-4666-8666-666666666666"
	e.apps.set("dev-gcp:team-a:studio-api", rotated, nil)
	e.wantReason(401, ReasonUnknownClient, "POST", orders, delegated("A333333"), jobJSON("team-a", "moved", ""))
	// A new client id is a new app for the operator group (#3715): no rebinding at order.
	e.wantReason(403, ReasonUnknownClient, "POST", orders, "user:"+rotated+":A333333", jobJSON("team-a", "rotated", ""))

	// Two profiles for the same app are ambiguous.
	liveProfile(t, e.db, "team-a", "twin", "77777777-7777-4777-8777-777777777777", "Read")
	e.wantReason(409, ReasonClientIDInUse, "POST", orders, "user:"+rotated+":A333333", jobJSON("team-a", "twin", ""))
}

// The team does not choose the client id: a typed one is replaced by the
// lookup, and no entry stores the profile unverified without an id.
func TestRealPostgresProfileClientIDFromLookup(t *testing.T) {
	e := newApisEnv(t)
	e.publish("copilot", "dolly", "C222222", "hent")
	base := nsBase + "aksel-studio/agentprofiles"
	foreign := "11111111-2222-4333-8444-555555555555"
	body := func(name string) string {
		return strings.Replace(profileJSON("aksel-studio", name, "", "copilot/dolly=hent"), seedClientID, foreign, 1)
	}
	p := decodeProfile(t, e.want(201, "POST", base, person("A111111"), body("typed")))
	if p.Status.Pending.Spec.Identity.EntraClientID != seedClientID || condOf(p.Status.Conditions, "IdentityVerified").Status != "True" {
		t.Fatalf("typed id was used: %+v", p.Status.Pending.Spec.Identity)
	}

	e.apps.set("dev-gcp:aksel-studio:studio-api", "", nil)
	e.exec(`UPDATE agent_profile_resources SET revoked = true WHERE name = 'typed'`)
	p = decodeProfile(t, e.want(201, "POST", base, person("A111111"), body("unresolved")))
	if p.Status.Pending.Spec.Identity.EntraClientID != "" || condOf(p.Status.Conditions, "IdentityVerified").Status == "True" {
		t.Fatalf("unresolved profile: %+v", p.Status)
	}
	var stored *string
	if err := e.db.pool.QueryRow(context.Background(), `SELECT entra_client_id::text FROM agent_profile_generations WHERE name = 'unresolved'`).Scan(&stored); err != nil || stored != nil {
		t.Fatalf("unresolved profile stored id %v %v", stored, err)
	}

	e.apps.set("dev-gcp:aksel-studio:studio-api", seedClientID, errors.New("AZURE_APP_PRE_AUTHORIZED_APPS: bad json"))
	e.wantReason(503, ReasonIdentityLookupFailed, "POST", base, person("A111111"), body("broken"))
}

// A generation blocked before the change hashed the client id the team typed;
// the same content submitted without it stays blocked.
func TestRealPostgresBlockedContentWithTypedClientID(t *testing.T) {
	e := newApisEnv(t)
	e.publish("copilot", "dolly", "C222222", "hent")
	body := profileJSON("aksel-studio", "old", "", "copilot/dolly=hent")
	var in struct{ Spec AgentProfileSpec }
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		t.Fatal(err)
	}
	spec, err := validateProfileSpec(in.Spec)
	if err != nil {
		t.Fatal(err)
	}
	hashes, err := canon.Hashes(spec) // still carries seedClientID, as before
	if err != nil {
		t.Fatal(err)
	}
	specJSON, _ := json.Marshal(spec)
	ctx := context.Background()
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO agent_profile_resources (namespace, name, revoked) VALUES ('aksel-studio', 'old', true)`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.pool.Exec(ctx, `INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash, entra_client_id, submitted_by, submitted_by_kind, blocked, grant_hashes)
		VALUES ('aksel-studio', 'old', 1, $1::jsonb, $2, $3::uuid, 'A111111', 'User', true, '{}')`, string(specJSON), hashes[0], seedClientID); err != nil {
		t.Fatal(err)
	}
	cur := decodeProfile(t, e.want(200, "GET", nsBase+"aksel-studio/agentprofiles/old", person("A111111"), ""))
	e.wantReason(422, ReasonContentBlocked, "PUT", nsBase+"aksel-studio/agentprofiles/old", person("A111111"),
		profileJSON("aksel-studio", "old", cur.Metadata.ResourceVersion, "copilot/dolly=hent"))
}
