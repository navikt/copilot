package api

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Shared fixtures for the run and agentøkt tests (#3812).

const appClientID = "55555555-5555-4555-8555-555555555555"

// delegated is a person's OBO token obtained by the app appClientID.
func delegated(ident string) string { return "user:" + appClientID + ":" + ident }

// liveProfile stores a published, unexpired profile with an active grant
// on a published copilot/dolly server and, for a non-empty clientID, a live
// workload binding of the same name for dev-gcp:<ns>:studio-api.
func liveProfile(t *testing.T, db *DB, ns, name, clientID, risk string) {
	t.Helper()
	spec := `{"principal":"Delegated","grants":[{"serverRef":{"group":"fleet.nav.no","kind":"MCPServer","namespace":"copilot","name":"dolly"},"allowedTools":["hent"],"maxRisk":"` + risk + `"}],"quota":{}}`
	ctx := context.Background()
	if _, err := db.pool.Exec(ctx, `INSERT INTO servers (namespace, name, published_version, status) VALUES ('copilot', 'dolly', 1, 'published') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO server_versions (namespace, name, version, route_path, target, upstream_url, enabled, tools, submitted_by, published_at, approved_via)
		VALUES ('copilot', 'dolly', 1, '/mcp/copilot/dolly', 'http://dolly', 'http://dolly', true, ARRAY['hent'], 'seed', now(), 'seed') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	// Published last, through the update the approval trigger checks (#3583).
	for _, q := range []string{
		`INSERT INTO agent_profile_resources (namespace, name) VALUES ($1, $2)`,
		`INSERT INTO agent_profile_generations (namespace, name, generation, spec, spec_hash, submitted_by, submitted_by_kind, submitted_by_oid,
			approved_at, expires_at, grant_hashes) VALUES ($1, $2, 1, $3::jsonb, 'v1:x', 'A111111', 'User', '` + testOid("A111111") + `', now(), now() + interval '1 day', '{"copilot/dolly":"v1:grant-dolly"}')`,
		`INSERT INTO agent_profile_grants (namespace, name, generation, server, content_hash, granted_by, granted_at) VALUES ($1, $2, 1, 'copilot/dolly', 'v1:grant-dolly', 'A222222', now())`,
		`INSERT INTO agent_profile_team_approvals (namespace, name, generation, content_hash, approved_by, approved_by_oid) VALUES ($1, $2, 1, 'v1:x', 'A555555', '` + testOid("A555555") + `')`,
		`UPDATE agent_profile_resources SET published_generation = 1 WHERE namespace = $1 AND name = $2`,
	} {
		args := []any{ns, name}
		if strings.Contains(q, "$3") {
			args = append(args, spec)
		}
		if _, err := db.pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	if clientID != "" {
		liveBinding(t, db, ns, name, name, "studio-api", clientID)
	}
}

// liveBinding stores a published workload binding ns/name for
// dev-gcp:<ns>:<app> with clientID, approved by the team and the operator
// group through the publish trigger.
func liveBinding(t *testing.T, db *DB, ns, name, profile, app, clientID string) {
	t.Helper()
	ctx := context.Background()
	spec := `{"profileRef":{"name":"` + profile + `"},"workloads":[{"cluster":"dev-gcp","namespace":"` + ns + `","app":"` + app + `"}]}`
	for _, q := range []string{
		`INSERT INTO workload_binding_resources (namespace, name) VALUES ($1, $2)`,
		`INSERT INTO workload_binding_generations (namespace, name, generation, spec, spec_hash, widening, submitted_by, submitted_by_kind, submitted_by_oid)
			VALUES ($1, $2, 1, '` + spec + `'::jsonb, 'v1:b', true, 'A111111', 'User', '` + testOid("A111111") + `')`,
		`INSERT INTO workload_binding_workloads (namespace, name, generation, cluster, workload_namespace, app, client_id, verified_at)
			VALUES ($1, $2, 1, 'dev-gcp', $1, '` + app + `', '` + clientID + `', now())`,
		`INSERT INTO workload_binding_approvals (namespace, name, generation, role, content_hash, approved_by, approved_by_oid) VALUES ($1, $2, 1, 'team', 'v1:b', 'A555555', '` + testOid("A555555") + `')`,
		`INSERT INTO workload_binding_approvals (namespace, name, generation, role, content_hash, approved_by, approved_by_oid) VALUES ($1, $2, 1, 'operator', 'v1:b', 'O777777', '` + testOid("O777777") + `')`,
		`UPDATE workload_binding_resources SET published_generation = 1 WHERE namespace = $1 AND name = $2`,
		`UPDATE workload_binding_workloads SET live = true WHERE namespace = $1 AND name = $2`,
	} {
		if _, err := db.pool.Exec(ctx, q, ns, name); err != nil {
			t.Fatal(err)
		}
	}
}

const (
	leaseLookupPath  = "/internal/v1/runtime/leases"
	runtimeGatewayID = "88888888-8888-4888-8888-888888888888" // distinct from appClientID, so the profile client cannot come from the caller
)

const tokenMarker = "ORDERER-TOKEN-MARKER-7f3a" //nolint:gosec // a fake marker, not a credential

// gcmSealer is a real AEAD, so an AAD mismatch fails as it does in Cloud KMS.
type gcmSealer struct {
	aead   cipher.AEAD
	down   atomic.Bool
	onOpen func()
	onSeal func()
}

func newGCMSealer() *gcmSealer {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	block, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(block)
	return &gcmSealer{aead: aead}
}

func (g *gcmSealer) Seal(_ context.Context, plaintext, aad []byte) ([]byte, error) {
	if g.onSeal != nil {
		g.onSeal()
	}
	if g.down.Load() {
		return nil, errors.New("kms encrypt: status 503")
	}
	nonce := make([]byte, g.aead.NonceSize())
	_, _ = rand.Read(nonce)
	return g.aead.Seal(nonce, nonce, plaintext, aad), nil
}

func (g *gcmSealer) Open(_ context.Context, sealed, aad []byte) ([]byte, error) {
	if g.down.Load() {
		return nil, errors.New("kms decrypt: status 503")
	}
	if g.onOpen != nil {
		g.onOpen()
	}
	n := g.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("short")
	}
	return g.aead.Open(nil, sealed[:n], sealed[n:], aad)
}

type fakeOBO struct {
	exp  time.Time
	fail bool
	oid  string // overrides the oid in the exchanged token
}

func (f *fakeOBO) Exchange(_ context.Context, userToken string) (string, error) {
	if f.fail || userToken == "" {
		return "", errors.New("texas exchange: status 400")
	}
	// The token's oid is the person behind the test token (user:<azp>:<ident>), else runPersonOid.
	oid := runPersonOid
	if parts := strings.Split(strings.TrimPrefix(userToken, "Bearer "), ":"); len(parts) >= 3 && parts[0] == "user" {
		oid = testOid(parts[2])
	}
	if f.oid != "" {
		oid = f.oid
	}
	return fakeJWT(f.exp, oid), nil
}

func fakeJWT(exp time.Time, oid string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc(fmt.Appendf(nil, `{"exp":%d,"oid":%q,"m":%q}`, exp.Unix(), oid, "x")) + "." + tokenMarker
}

func testOrderer() *ordererTokens {
	return &ordererTokens{sealer: newGCMSealer(), obo: &fakeOBO{exp: time.Now().Add(30 * time.Minute)}}
}
