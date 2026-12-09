package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/navikt/copilot/fleet-gateway/internal/oauth"
	"github.com/navikt/copilot/fleet-gateway/internal/oauth/server"
)

func (te *testEnv) refresh(rt string) (int, map[string]any) {
	return te.postToken(url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rt},
		"client_id":     {te.clientID},
	})
}

func TestSeal_RejectsOversizedPlaintext(t *testing.T) {
	kr, err := parseKeyRing("k1:" + testKeyBase64(t, false))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kr.Seal([]byte("aad"), make([]byte, sealMaxPlaintext+1)); err == nil {
		t.Fatal("expected oversized plaintext to be rejected")
	}
	if _, err := kr.Seal([]byte("aad"), make([]byte, 1024)); err != nil {
		t.Fatalf("normal plaintext must seal: %v", err)
	}
}

func TestRefreshToken_NewTokenSmallAndLegacySessionDecodes(t *testing.T) {
	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	groups := make([]string, 0, 100)
	for i := 0; i < 100; i++ {
		groups = append(groups, fmt.Sprintf("%08d-aaaa-bbbb-cccc-dddddddddddd", i))
	}
	te.groups = append(te.groups, groups...)

	// Newly issued RTs ignore groups from Entra claims and stay under server.MaxRefreshTokenLen.
	_, newRT, _ := te.obtainTokensForResource(te.resource)
	if len(newRT) > server.MaxRefreshTokenLen {
		t.Fatalf("new RT should stay under maxRefreshTokenLen (%d), got %d", server.MaxRefreshTokenLen, len(newRT))
	}

	now := te.gw.now()

	// Legacy session JSON with a "groups" key must also decode from the session store.
	legacySessJSON, err := json.Marshal(map[string]any{
		"client_id":   te.clientID,
		"resource":    te.resource,
		"entra_token": te.entraToken,
		"nav_ident":   te.navIdent,
		"groups":      groups,
		"issued_at":   now,
		"expiry":      now.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("marshal legacy session: %v", err)
	}
	sessHash := oauth.HashToken("legacy-access-token")
	if err = te.gw.store.Put(context.Background(), kindSession, sessHash, legacySessJSON, time.Hour); err != nil {
		t.Fatalf("put legacy session: %v", err)
	}
	gotSess, ok, err := te.gw.getSession(context.Background(), sessHash)
	if err != nil || !ok {
		t.Fatalf("get legacy session: ok=%v err=%v", ok, err)
	}
	if gotSess.NAVIdent != te.navIdent || gotSess.EntraToken != te.entraToken {
		t.Fatalf("unexpected decoded legacy session: %+v", gotSess)
	}
}

func TestRefreshToken_RealisticSizeWithoutGroups(t *testing.T) {
	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	te.mu.Lock()
	te.entraRefreshToken = strings.Repeat("r", 2048)
	te.mu.Unlock()

	_, rt, _ := te.obtainTokensForResource(te.resource)
	if rt == "" {
		t.Fatal("a 2 KiB Entra RT must yield a refresh token")
	}
	t.Logf("sealed RT length with 2 KiB Entra RT = %d (maxRefreshTokenLen = %d)", len(rt), server.MaxRefreshTokenLen)
	if len(rt) > server.MaxRefreshTokenLen {
		t.Fatalf("sealed RT with 2 KiB Entra RT (%d bytes) exceeds maxRefreshTokenLen (%d)", len(rt), server.MaxRefreshTokenLen)
	}
}

func TestRefreshToken_ExpIsAbsoluteAcrossMaxAgeChange(t *testing.T) {
	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	_, rt, _ := te.obtainTokensForResource(te.resource)
	te.gw.cfg.SessionMaxAge = 48 * time.Hour // operator raises the limit later
	te.advance(13 * time.Hour)
	if status, body := te.refresh(rt); status != http.StatusBadRequest {
		t.Fatalf("exp must stay fixed at issue time, got %d (%v)", status, body)
	}
}

func TestRefreshToken_LoweredMaxAgeRejectsAndClampsRefresh(t *testing.T) {
	t.Run("rejects refresh past lowered SessionMaxAge", func(t *testing.T) {
		te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
		_, rt, _ := te.obtainTokensForResource(te.resource)
		te.gw.cfg.SessionAbsoluteMaxAge = time.Hour
		te.advance(2 * time.Hour)
		if status, body := te.refresh(rt); status != http.StatusBadRequest || body["error"] != "invalid_grant" {
			t.Fatalf("expected 400 invalid_grant after SessionMaxAge lowered past elapsed time, got %d (%v)", status, body)
		}
	})

	t.Run("clamps expires_in and issued session stays alive within lowered SessionMaxAge", func(t *testing.T) {
		te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
		_, rt, _ := te.obtainTokensForResource(te.resource)
		te.gw.cfg.SessionAbsoluteMaxAge = time.Hour
		te.advance(45 * time.Minute)
		status, body := te.refresh(rt)
		if status != http.StatusOK {
			t.Fatalf("expected 200 within lowered SessionMaxAge, got %d (%v)", status, body)
		}
		exp, _ := body["expires_in"].(float64)
		if exp <= 0 || exp > 900 {
			t.Fatalf("expected expires_in clamped to remaining <=900s, got %v", exp)
		}
		at, _ := body["access_token"].(string)
		if _, ok, err := te.gw.getSession(context.Background(), oauth.HashToken(at)); err != nil || !ok {
			t.Fatalf("issued session must be readable from store: ok=%v err=%v", ok, err)
		}
	})
}

func TestRefreshToken_ReplayRevokesFamily(t *testing.T) {
	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	_, rt1, _ := te.obtainTokensForResource(te.resource)
	status, body := te.refresh(rt1)
	if status != http.StatusOK {
		t.Fatalf("first refresh: %d (%v)", status, body)
	}
	rt2, _ := body["refresh_token"].(string)
	te.advance(te.gw.cfg.RefreshGraceWindow)
	if status, _ := te.refresh(rt1); status != http.StatusBadRequest {
		t.Fatalf("replay after the grace window must be rejected, got %d", status)
	}
	if status, _ := te.refresh(rt2); status != http.StatusBadRequest {
		t.Fatalf("newest RT in family must be revoked after replay, got %d", status)
	}
}

// Inside the grace window the previous RT gets the same pair again, without a
// second Entra call; at the window's end it is reuse and kills the family.
func TestRefreshToken_GraceWindowBoundary(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after time.Duration
		grace bool
	}{
		{"just inside", 30*time.Second - time.Millisecond, true},
		{"at end", 30 * time.Second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
			if te.gw.cfg.RefreshGraceWindow != 30*time.Second {
				t.Fatalf("default grace window = %s, want 30s", te.gw.cfg.RefreshGraceWindow)
			}
			_, rt1, _ := te.obtainTokensForResource(te.resource)
			status, first := te.refresh(rt1)
			if status != http.StatusOK {
				t.Fatalf("first refresh: %d (%v)", status, first)
			}
			te.advance(tc.after)
			status, again := te.refresh(rt1)
			if !tc.grace {
				if status != http.StatusBadRequest {
					t.Fatalf("replay at window end: want 400, got %d (%v)", status, again)
				}
				rt2, _ := first["refresh_token"].(string)
				if st, _ := te.refresh(rt2); st != http.StatusBadRequest {
					t.Fatalf("family must be revoked after replay outside the window, got %d", st)
				}
				return
			}
			if status != http.StatusOK || again["access_token"] != first["access_token"] || again["refresh_token"] != first["refresh_token"] {
				t.Fatalf("replay in window: want 200 with the same pair, got %d (%v)", status, again)
			}
			te.mu.Lock()
			n := te.entraRefreshCount
			te.mu.Unlock()
			if n != 1 {
				t.Fatalf("grace replay must not call Entra again, count=%d", n)
			}
			rt2, _ := first["refresh_token"].(string)
			if status, body := te.refresh(rt2); status != http.StatusOK {
				t.Fatalf("new RT must still work after a grace replay, got %d (%v)", status, body)
			}
		})
	}
}

// Only the immediately previous RT qualifies: once the new RT is rotated too,
// replaying the old one is reuse even inside the window.
func TestRefreshToken_GraceOnlyForImmediatelyPrevious(t *testing.T) {
	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	_, rt1, _ := te.obtainTokensForResource(te.resource)
	_, b := te.refresh(rt1)
	rt2, _ := b["refresh_token"].(string)
	status, b := te.refresh(rt2)
	if status != http.StatusOK {
		t.Fatalf("second rotation: %d (%v)", status, b)
	}
	rt3, _ := b["refresh_token"].(string)
	if status, _ := te.refresh(rt1); status != http.StatusBadRequest {
		t.Fatalf("replay of a token two rotations back must be rejected, got %d", status)
	}
	if status, _ := te.refresh(rt3); status != http.StatusBadRequest {
		t.Fatalf("family must be revoked, got %d", status)
	}
}

func TestRefreshToken_TransientUpstreamDoesNotBurnRT(t *testing.T) {
	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	_, rt, _ := te.obtainTokensForResource(te.resource)

	te.mu.Lock()
	te.entraRefreshStatus = http.StatusServiceUnavailable
	te.mu.Unlock()
	if status, _ := te.refresh(rt); status != http.StatusServiceUnavailable {
		t.Fatalf("transient upstream error must be 503, got %d", status)
	}

	te.mu.Lock()
	te.entraRefreshStatus = http.StatusOK
	te.mu.Unlock()
	te.advance(server.RefreshPendingTTL + time.Second)
	if status, body := te.refresh(rt); status != http.StatusOK {
		t.Fatalf("RT must survive a transient failure, got %d (%v)", status, body)
	}
}

func TestRefreshToken_RevokeSurvivesLoweredThenRaisedHardCap(t *testing.T) {
	buf := captureAudit(t)
	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	_, rt1, _ := te.obtainTokensForResource(te.resource)

	// The cap is lowered while rt1 is rotated and replayed; the family revocation
	// must outlive the lowered cap, or raising it again would revive rt2.
	te.gw.cfg.SessionAbsoluteMaxAge = time.Hour
	status, body := te.refresh(rt1)
	if status != http.StatusOK {
		t.Fatalf("first refresh: %d (%v)", status, body)
	}
	rt2, _ := body["refresh_token"].(string)

	te.advance(30 * time.Minute) // past the grace window, inside the lowered cap
	if status, body := te.refresh(rt1); status != http.StatusBadRequest {
		t.Fatalf("replay of used RT: got %d (%v), want 400", status, body)
	}
	if got := lastRefreshOutcome(buf); !strings.Contains(got, `"outcome":"replayed_family_revoked"`) {
		t.Fatalf("want replayed_family_revoked, got %s", got)
	}

	te.advance(2 * time.Hour) // past the lowered cap
	te.gw.cfg.SessionAbsoluteMaxAge = 7 * 24 * time.Hour
	if status, body := te.refresh(rt2); status != http.StatusBadRequest {
		t.Fatalf("newest RT must stay revoked after the cap is raised again: got %d (%v)", status, body)
	}
	if got := lastRefreshOutcome(buf); !strings.Contains(got, `"outcome":"family_revoked"`) {
		t.Fatalf("want family_revoked (denylist path), got %s", got)
	}
}

// An Entra RT that seals past MaxRefreshTokenLen must not yield a refresh token
// that refresh and revoke would refuse later: login still succeeds without one.
func TestRefreshToken_OversizedAtIssuanceIsOmitted(t *testing.T) {
	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	te.mu.Lock()
	te.entraRefreshToken = strings.Repeat("r", server.MaxRefreshTokenLen)
	te.mu.Unlock()

	at, rt, _ := te.obtainTokensForResource(te.resource)
	if at == "" || rt != "" {
		t.Fatalf("want access token and no refresh token, got at=%q rt len=%d", at, len(rt))
	}
}

// A rotation whose new Entra RT seals past the limit ends the family with
// invalid_grant (client logs in again), never a 500 or an unusable token.
func TestRefreshToken_OversizedAtRotationIsInvalidGrant(t *testing.T) {
	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	_, rt, _ := te.obtainTokensForResource(te.resource)
	if rt == "" {
		t.Fatal("expected refresh token")
	}
	te.mu.Lock()
	te.entraRotatedRT = strings.Repeat("r", server.MaxRefreshTokenLen)
	te.mu.Unlock()

	status, body := te.refresh(rt)
	if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Fatalf("want 400 invalid_grant, got %d (%v)", status, body)
	}
	te.mu.Lock()
	before := te.entraRefreshCount
	te.mu.Unlock()
	te.advance(server.RefreshPendingTTL + time.Second)
	status, body = te.refresh(rt)
	te.mu.Lock()
	after := te.entraRefreshCount
	te.mu.Unlock()
	if status != http.StatusBadRequest || body["error"] != "invalid_grant" || after != before {
		t.Fatalf("retry after pending TTL: want 400 without Entra, got %d (%v), entra calls %d->%d", status, body, before, after)
	}
}

// If the family revocation cannot be stored, the oversized rotation answers 503
// rather than a terminal 400 that leaves the RT replayable.
func TestRefreshToken_OversizedAtRotationStoreFailureIs503(t *testing.T) {
	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	_, rt, _ := te.obtainTokensForResource(te.resource)
	te.gw.store = &failingStore{SessionStore: te.gw.store, failRevoke: errors.New("db unavailable")}
	te.handler = te.gw.routes()
	te.mu.Lock()
	te.entraRotatedRT = strings.Repeat("r", server.MaxRefreshTokenLen)
	te.mu.Unlock()
	if status, body := te.refresh(rt); status != http.StatusServiceUnavailable {
		t.Fatalf("want 503, got %d (%v)", status, body)
	}
}

// entraRTForSealedLen returns an Entra RT length whose sealed token decodes to
// raw bytes, measured from a 2 KiB baseline ('r' needs no JSON escaping).
func entraRTForSealedLen(t *testing.T, raw int) int {
	t.Helper()
	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	te.mu.Lock()
	te.entraRefreshToken = strings.Repeat("r", 2048)
	te.mu.Unlock()
	_, rt, _ := te.obtainTokensForResource(te.resource)
	blob, err := base64.RawURLEncoding.DecodeString(rt)
	if err != nil {
		t.Fatal(err)
	}
	return 2048 + raw - len(blob)
}

// 3072 raw bytes encode to exactly 4096; 3073 to 4098, the next attainable length.
func TestRefreshToken_SealedSizeBoundary(t *testing.T) {
	n := entraRTForSealedLen(t, 3072)

	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	te.mu.Lock()
	te.entraRefreshToken = strings.Repeat("r", n)
	te.mu.Unlock()
	_, rt, _ := te.obtainTokensForResource(te.resource)
	if len(rt) != server.MaxRefreshTokenLen {
		t.Fatalf("want RT of exactly %d, got %d", server.MaxRefreshTokenLen, len(rt))
	}
	if status, body := te.refresh(rt); status != http.StatusOK {
		t.Fatalf("refresh at the limit: %d (%v)", status, body)
	}
	_, rt2, _ := te.obtainTokensForResource(te.resource)
	if s, _ := postRevoke(te.handler, rt2, te.clientID); s != http.StatusOK {
		t.Fatalf("revoke at the limit: %d", s)
	}
	if status, _ := te.refresh(rt2); status != http.StatusBadRequest {
		t.Fatalf("revoked RT at the limit must be refused, got %d", status)
	}

	te.mu.Lock()
	te.entraRefreshToken = strings.Repeat("r", n+1)
	te.mu.Unlock()
	if _, rt3, _ := te.obtainTokensForResource(te.resource); rt3 != "" {
		t.Fatalf("RT of %d (over the limit) must not be issued", len(rt3))
	}
}

// A ~1 MiB Entra RT is refused by the raw cap before Seal, so login answers 200
// without a refresh token instead of Seal's "plaintext too large" 500.
func TestSealRefreshToken_HugeEntraRTIsTooLarge(t *testing.T) {
	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	_, err := te.gw.oauth().SealRefreshToken(server.RTPayload{V: 1, JTI: "j", FID: "f", IAT: 1, EXP: 2, ABS: 3, ClientID: "c", Resource: "r", NAVIdent: "n", EntraRT: strings.Repeat("r", 1<<20)})
	if !errors.Is(err, server.ErrRefreshTokenTooLarge) {
		t.Fatalf("want ErrRefreshTokenTooLarge, got %v", err)
	}
}

// sealLegacyRT seals p the way an older pod could: no abs, any size up to 16 KiB.
func sealLegacyRT(t *testing.T, te *testEnv, p server.RTPayload) string {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := te.gw.rtKeys.Seal([]byte("fgw-rt-v1"), raw)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(blob)
}

// During a rolling deploy an old pod may still accept an RT the new pod would
// refuse to refresh. /revoke on the new pod must still end that family.
func TestRevoke_OldPodRefreshTokenEndsFamily(t *testing.T) {
	for _, tc := range []struct {
		name    string
		abs     bool
		entraRT string
	}{
		{"over 4 KiB", true, strings.Repeat("r", 6000)},
		{"without abs", false, "entra-rt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
			_, rt, _ := te.obtainTokensForResource(te.resource)
			p, err := te.gw.oauth().OpenRefreshToken(rt)
			if err != nil {
				t.Fatal(err)
			}
			old := *p
			old.JTI = "old-pod-jti"
			old.EntraRT = tc.entraRT
			if !tc.abs {
				old.ABS = 0
			}
			legacy := sealLegacyRT(t, te, old)
			if status, _ := te.refresh(legacy); status != http.StatusBadRequest {
				t.Fatalf("refresh must still refuse the old token, got %d", status)
			}
			if s, _ := postRevoke(te.handler, legacy, te.clientID); s != http.StatusOK {
				t.Fatalf("revoke: %d", s)
			}
			gone, err := te.gw.store.IsRevoked(context.Background(), "fam:"+old.FID)
			if err != nil || !gone {
				t.Fatalf("family must be revoked: gone=%v err=%v", gone, err)
			}
			if status, _ := te.refresh(rt); status != http.StatusBadRequest {
				t.Fatalf("sibling RT in the revoked family must be refused, got %d", status)
			}
		})
	}
}

// An older pod may have stored an oversized successor in the grace record; a new
// pod must not hand it out.
func TestRefreshToken_GraceRefusesOversizedStoredRT(t *testing.T) {
	te := newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false))
	_, rt, _ := te.obtainTokensForResource(te.resource)
	payload, err := te.gw.oauth().OpenRefreshToken(rt)
	if err != nil {
		t.Fatal(err)
	}
	if status, body := te.refresh(rt); status != http.StatusOK {
		t.Fatalf("refresh: %d (%v)", status, body)
	}
	ctx := context.Background()
	raw, ok, err := te.gw.store.Get(ctx, kindRefreshGrace, payload.JTI)
	if err != nil || !ok {
		t.Fatalf("grace pair missing: %v", err)
	}
	var gr map[string]any
	if err = json.Unmarshal(raw, &gr); err != nil {
		t.Fatal(err)
	}
	gr["refresh_token"] = strings.Repeat("A", server.MaxRefreshTokenLen+1)
	if raw, err = json.Marshal(gr); err != nil {
		t.Fatal(err)
	}
	if err = te.gw.store.Put(ctx, kindRefreshGrace, payload.JTI, raw, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, ok, err = te.gw.oauth().GraceResponse(ctx, payload.JTI, payload.FID); err != nil || ok {
		t.Fatalf("oversized grace RT served: ok=%v err=%v", ok, err)
	}
}
