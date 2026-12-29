package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every team can read the gateway's logs, so no line may hold a NAVident; each
// line that names a person carries the user key instead (#3681).
func TestLogsCarryUserKeyNotNAVident(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	te := withLockoutKey(t, newClientEncryptedTestEnv(t, "k1:"+testKeyBase64(t, false)))
	issued := "sess-1"
	setUpstreamSessionID(te, &issued)

	check := func(step, msg, outcome, field, ident string) {
		t.Helper()
		out := buf.String()
		buf.Reset()
		if strings.Contains(strings.ToUpper(out), ident) {
			t.Errorf("%s: NAVident in the logs:\n%s", step, out)
		}
		for line := range strings.Lines(out) {
			var e map[string]any
			if json.Unmarshal([]byte(line), &e) == nil && e["msg"] == msg && (outcome == "" || e["outcome"] == outcome) && e[field] == logKey(ident) {
				return
			}
		}
		t.Errorf("%s: no %q line with %s=%s:\n%s", step, msg, field, logKey(ident), out)
	}

	req := httptest.NewRequest(http.MethodGet, te.authorizeURL(map[string]string{"prompt": "none"}, consentVerifier), nil)
	_ = te.callback(te.followToEntra(req)).Body.Close()
	check("login without consent", "audit login", "consent_required", "user_key", "Z123456")

	token, refresh, _ := te.obtainTokensForResource(te.resource)
	check("login", "audit login", "ok", "user_key", "Z123456")

	mcpPost(te, token, "")
	check("mcp call", "audit mcp", "", "jwt.sub", "Z123456")

	te.gw.cfg.MCPSessionUserCap = 1
	issued = "sess-2"
	mcpPost(te, token, "")
	check("session cap", "mcp session bind skipped: per-user cap reached", "", "user_key", "Z123456")

	if status, body := te.refresh(refresh); status != http.StatusOK {
		t.Fatalf("refresh: %d %v", status, body)
	}
	check("refresh", "audit refresh", "ok", "user_key", "Z123456")

	te.navIdent = "B654321"
	other := te.obtainAccessTokenForResource(te.resource)
	mcpPost(te, other, "sess-1")
	check("another user's session", "mcp session id belongs to another user", "", "user_key", "B654321")

	if _, err := te.gw.lockOutUser(context.Background(), "Z123456", "Z654321"); err != nil {
		t.Fatal(err)
	}
	te.gw.drainLockoutAudit(context.Background())
	check("lockout operator", "audit lockout", "ok", "operator", "Z654321")
}

func TestPrintUserKeys(t *testing.T) {
	var out strings.Builder
	if err := printUserKeys(strings.NewReader(" z123456 \n\nB654321\n"), &out, testLockoutKey+"\n"); err != nil {
		t.Fatal(err)
	}
	if want := logKey("Z123456") + " Z123456\n" + logKey("B654321") + " B654321\n"; out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
	if err := printUserKeys(strings.NewReader("Z123456"), &out, " "); err == nil {
		t.Error("a missing LOCKOUT_KEY must fail: the keys would match nothing in the logs")
	}
}
