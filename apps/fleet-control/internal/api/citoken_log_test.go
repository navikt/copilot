package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// captureLog points slog at a buffer for the test and returns the WARN records named "fleet-ci request refused".
func captureLog(t *testing.T) func() []map[string]any {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return func() []map[string]any {
		var out []map[string]any
		for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
			var m map[string]any
			if json.Unmarshal([]byte(line), &m) == nil && m["msg"] == "fleet-ci request refused" {
				out = append(out, m)
			}
		}
		buf.Reset()
		return out
	}
}

// A refused CI request logs one WARN naming the guard, the request id and the reason, never the token.
func TestCIDenyLogged(t *testing.T) {
	logs := captureLog(t)
	h, _, _ := ciServer(t)
	cases := map[string]struct {
		check, reason string
		code          float64
		mut           func(map[string]any)
	}{
		"workflow_ref": {"workflow_ref", ReasonWorkflowNotAllowed, 403, func(c map[string]any) {
			c["job_workflow_ref"] = "navikt/x/.github/workflows/a.yml@refs/tags/v1\n\x1bfake"
		}},
		"workflow_sha": {"workflow_sha", ReasonWorkflowNotAllowed, 403, func(c map[string]any) {
			c["job_workflow_sha"] = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		}},
		"event":              {"event", ReasonForbidden, 403, func(c map[string]any) { c["event_name"] = "pull_request_target" }},
		"runner_environment": {"runner_environment", ReasonForbidden, 403, func(c map[string]any) { c["runner_environment"] = "self-hosted" }},
		"repository_owner":   {"repository_owner", ReasonUnauthorized, 401, func(c map[string]any) { c["repository_owner_id"] = "1" }},
	}
	for name, tc := range cases {
		tok := ciToken("log-"+name, tc.mut)
		req := httptest.NewRequest(http.MethodPost, applySetsPath, strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+ciEntra)
		req.Header.Set("X-Fleet-GitHub-Token", tok)
		req.Header.Set("X-Request-Id", "req-"+name)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		got := logs()
		if len(got) != 1 {
			t.Fatalf("%s: %d refusal logs, want 1", name, len(got))
		}
		l := got[0]
		if l["level"] != "WARN" || l["request_id"] != "req-"+name || l["check"] != tc.check || l["reason"] != tc.reason ||
			l["status"] != strconv.Itoa(int(tc.code)) || float64(rec.Code) != tc.code {
			t.Errorf("%s: log %v, response %d", name, l, rec.Code)
		}
		if l["repository_id"] != "123" || l["ref"] != "refs/heads/main" {
			t.Errorf("%s: claim fields %v", name, l)
		}
		raw, _ := json.Marshal(l)
		if strings.Contains(string(raw), tok) || strings.Contains(string(raw), strings.Split(tok, ".")[2]) {
			t.Errorf("%s: token in log", name)
		}
		if s, _ := l["job_workflow_ref"].(string); strings.ContainsAny(s, "\n\x1b") {
			t.Errorf("%s: control characters in log: %q", name, s)
		}
	}
}

// ref_protected is decided after the token passed, on the binding: the claim values come from the verified token.
func TestRealPostgresCIDenyLoggedRefProtected(t *testing.T) {
	e := newApplySetEnv(t)
	e.boundBinding("team-a", "app", ciRepo)
	logs := captureLog(t)
	e.wantApply(http.StatusForbidden, ReasonBranchNotProtected, applyBody("team-a", "app"), func(c map[string]any) { c["ref_protected"] = "false" })
	got := logs()
	if len(got) != 1 || got[0]["check"] != "ref_protected" || got[0]["reason"] != ReasonBranchNotProtected || got[0]["repository_id"] != "123" {
		t.Fatalf("logs = %v", got)
	}
}

func TestLogClean(t *testing.T) {
	if got := logClean("a\r\nb\x00c" + strings.Repeat("x", 300)); strings.ContainsAny(got, "\r\n\x00") || len(got) > 200 {
		t.Errorf("logClean = %q", got)
	}
}

// A rejected CI body logs the reason and spec path, never the value from the file.
func TestCIRejectLogged(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	writeCIStatus(httptest.NewRecorder(), r, invalid("spec.objects[0].kind", "kind %q is not allowed", "SECRETVALUE"))
	var m map[string]any
	if err := json.Unmarshal([]byte(strings.SplitN(buf.String(), "\n", 2)[0]), &m); err != nil || m["msg"] != "fleet-ci request rejected" || m["level"] != "WARN" ||
		m["status"] != "422" || m["reason"] != ReasonInvalid || m["field"] != "spec.objects[0].kind" || strings.Contains(buf.String(), "SECRETVALUE") {
		t.Fatalf("log = %s", buf.String())
	}
}
