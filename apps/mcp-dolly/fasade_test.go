package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
)

type fasadeFake struct {
	mu       sync.Mutex
	reqs     []recordedReq
	accept   string
	owner    string
	stopCode int
	stopBody any
	postCode int
	postBody any
	noGroup  bool
}

func (f *fasadeFake) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.reqs = append(f.reqs, recordedReq{r.Method, r.URL.Path, r.URL.RawQuery})
	f.accept = r.Header.Get("Accept")
	f.mu.Unlock()
	switch {
	case r.URL.Path == "/api/v1/bruker/current":
		writeJSON(w, http.StatusOK, map[string]any{"brukerId": "me"})
	case r.URL.Path == "/api/v1/gruppe/42/page/0":
		writeJSON(w, http.StatusOK, map[string]any{"id": 42, "navn": "g", "antallBestillinger": 1,
			"opprettetAv": map[string]any{"brukerId": f.owner},
			"identer":     []map[string]any{{"ident": "1", "bestillingId": []int64{7}, "bestillinger": []any{map[string]any{"feil": "x"}}}}})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/dolly/bestilling/7":
		gid := 42
		if f.noGroup {
			gid = 0
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": 7, "gruppeId": gid, "ferdig": true, "bestilling": map[string]any{"secret": "drop-me"},
			"status": []map[string]any{{"id": "PDL_FORVALTER", "statuser": []map[string]any{{"melding": "Feil: ugyldig adresse", "identer": []string{"1"}}, {"melding": "FEIL: Element: mangler"}, {"melding": "OK"}}}}}) //nolint:misspell // Dolly field name
	case r.Method == http.MethodPut && r.URL.Path == "/api/v1/dolly/bestilling/7/stop":
		if f.stopCode != 0 {
			w.Header().Set("Content-Type", "application/problem+json")
			writeJSON(w, f.stopCode, f.stopBody)
			return
		}
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/dolly/bestilling/gruppe/42":
		if f.postCode != 0 {
			w.Header().Set("Content-Type", "application/problem+json")
			writeJSON(w, f.postCode, f.postBody)
			return
		}
		writeJSON(w, http.StatusOK, 99)
	default:
		http.NotFound(w, r)
	}
}

func (f *fasadeFake) has(method, path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.reqs, func(r recordedReq) bool { return r.method == method && r.path == path })
}

func (f *fasadeFake) sent(method string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.reqs, func(r recordedReq) bool { return r.method == method })
}

func newFasade(t *testing.T, owner string) (*server, *fasadeFake) {
	t.Helper()
	f := &fasadeFake{owner: owner}
	srv := newTestServer(t, defaultTexasHandler("obo-tok"), f.handler)
	srv.cfg.EnableCreateOrder = true
	return srv, f
}

func stopConfirmed(t *testing.T, srv *server) map[string]any {
	t.Helper()
	args := map[string]any{"bestillingId": 7}
	_, out := callToolModern(t, srv.routes(), "in", "stop_order", args)
	tok := previewToken(t, out)
	if tok == "" {
		return out
	}
	args[confirmTokenKey] = tok
	_, out = callToolModern(t, srv.routes(), "in", "stop_order", args)
	return out
}

func TestStopOrderRefusesForeignGroup(t *testing.T) {
	srv, f := newFasade(t, "someone-else")
	out := stopConfirmed(t, srv)
	if txt, isErr := extractToolText(t, out); !isErr || !strings.Contains(txt, "not owned") {
		t.Fatalf("want ownership error, got %q err=%v", txt, isErr)
	}
	if f.sent(http.MethodPut) {
		t.Fatal("PUT stop was sent for a group the user does not own")
	}
}

func TestStopOrderNeedsConfirmation(t *testing.T) {
	srv, f := newFasade(t, "me")
	_, out := callToolModern(t, srv.routes(), "in", "stop_order", map[string]any{"bestillingId": 7})
	if txt, _ := extractToolText(t, out); !strings.Contains(txt, "NOT stopped") || f.sent(http.MethodPut) {
		t.Fatalf("step 1 must only preview: %q", txt)
	}
	_, out = callToolModern(t, srv.routes(), "in", "stop_order", map[string]any{"bestillingId": 7, confirmTokenKey: "bogus"})
	if _, isErr := extractToolText(t, out); !isErr || f.sent(http.MethodPut) {
		t.Fatal("invalid token must not stop the order")
	}
	srv.cfg.TwoStepOrder = false
	_, out = callToolModern(t, srv.routes(), "in", "stop_order", map[string]any{"bestillingId": 7})
	if txt, isErr := extractToolText(t, out); !isErr || !strings.Contains(txt, "elicitation") || f.sent(http.MethodPut) {
		t.Fatalf("without elicitation and two-step the stop must be refused: %q", txt)
	}
}

func TestStopOrderSendsPutOnlyAndKeepsQuota(t *testing.T) {
	srv, f := newFasade(t, "me")
	before, _ := srv.store.remaining(t.Context(), srv.quota.hashUser("Z123456"), srv.now())
	out := stopConfirmed(t, srv)
	if txt, isErr := extractToolText(t, out); isErr || !strings.Contains(txt, "stopped") {
		t.Fatalf("stop failed: %q", txt)
	}
	if !f.has(http.MethodPut, "/api/v1/dolly/bestilling/7/stop") || f.sent(http.MethodDelete) {
		t.Fatalf("want PUT stop and no DELETE, got %+v", f.reqs)
	}
	for _, r := range f.reqs {
		if strings.Contains(r.path, "fraidenter") || strings.Contains(r.path, "importfrapdl") {
			t.Fatalf("forbidden path called: %s", r.path)
		}
	}
	if after, _ := srv.store.remaining(t.Context(), srv.quota.hashUser("Z123456"), srv.now()); after != before {
		t.Fatalf("quota changed by stop: %d -> %d", before, after)
	}
}

func TestStopOrderSurfacesDollyDetail(t *testing.T) {
	srv, f := newFasade(t, "me")
	f.stopCode = http.StatusBadRequest
	f.stopBody = map[string]any{"status": 400, "detail": "Bestillingen er allerede ferdigstilt"}
	out := stopConfirmed(t, srv)
	if txt, isErr := extractToolText(t, out); !isErr || !strings.Contains(txt, "allerede ferdigstilt") {
		t.Fatalf("want Dolly detail, got %q", txt)
	}
}

func TestStopOrderDisabledWithoutCreateOrder(t *testing.T) {
	srv, f := newFasade(t, "me")
	srv.cfg.EnableCreateOrder = false
	_, out := callToolModern(t, srv.routes(), "in", "stop_order", map[string]any{"bestillingId": 7})
	if errCode(out) != mcpCodeInvalidParams || len(f.reqs) != 0 {
		t.Fatalf("stop_order must be unknown when writes are off: %+v", out)
	}
}

func orderArgs() map[string]any {
	return map[string]any{"gruppeId": 42, "antall": 3, "environments": []string{"q1"}}
}

func TestCreateOrderReturnsBareBestillingID(t *testing.T) {
	srv, f := newFasade(t, "me")
	_, out := callOrderConfirmed(t, srv, orderArgs())
	txt, isErr := extractToolText(t, out)
	var got struct {
		ID int64 `json:"bestillingId"`
	}
	if isErr || json.Unmarshal([]byte(txt), &got) != nil || got.ID != 99 {
		t.Fatalf("want bestillingId 99, got %q", txt)
	}
	if !f.has(http.MethodPost, "/api/v1/dolly/bestilling/gruppe/42") {
		t.Fatalf("wrong create path: %+v", f.reqs)
	}
	if !strings.Contains(f.accept, "application/problem+json") {
		t.Fatalf("Accept = %q, must allow problem+json", f.accept)
	}
}

func TestCreateOrder400SurfacesDetailCapsItAndRefundsQuota(t *testing.T) {
	srv, f := newFasade(t, "me")
	f.postCode = http.StatusBadRequest
	f.postBody = map[string]any{"status": 400, "detail": "Ugyldig miljø\nq9 " + strings.Repeat("x", 2000)}
	user := srv.quota.hashUser("Z123456")
	before, _ := srv.store.remaining(t.Context(), user, srv.now())
	_, out := callOrderConfirmed(t, srv, orderArgs())
	txt, isErr := extractToolText(t, out)
	if !isErr || !strings.Contains(txt, "Ugyldig miljø q9") {
		t.Fatalf("want Dolly detail, got %q", txt)
	}
	if strings.Contains(txt, "\n") || len([]rune(txt)) > 600 {
		t.Fatalf("detail not sanitised/capped: %d runes", len([]rune(txt)))
	}
	if after, _ := srv.store.remaining(t.Context(), user, srv.now()); after != before {
		t.Fatalf("a 400 starts no order; quota must be refunded: %d -> %d", before, after)
	}
}

func TestCreateOrderWithoutBareIDKeepsQuota(t *testing.T) {
	srv, f := newFasade(t, "me")
	f.postCode = http.StatusOK
	f.postBody = map[string]any{"id": 5}
	user := srv.quota.hashUser("Z123456")
	before, _ := srv.store.remaining(t.Context(), user, srv.now())
	_, out := callOrderConfirmed(t, srv, orderArgs())
	if _, isErr := extractToolText(t, out); !isErr {
		t.Fatal("an object where the bare id is expected must be an error")
	}
	if after, _ := srv.store.remaining(t.Context(), user, srv.now()); after != before-3 {
		t.Fatalf("the order may have started; quota must stay charged: %d -> %d", before, after)
	}
}

func TestGetOrderSummarisesAndHighlightsErrors(t *testing.T) {
	srv, _ := newFasade(t, "me")
	_, out := callToolModern(t, srv.routes(), "in", "dolly_get_order", map[string]any{"bestillingId": 7})
	txt, isErr := extractToolText(t, out)
	if isErr || strings.Contains(txt, "drop-me") {
		t.Fatalf("summary must drop the raw bestilling: %q", txt)
	}
	var got struct {
		Errors []string `json:"errors"`
		Ferdig bool     `json:"ferdig"`
	}
	if json.Unmarshal([]byte(txt), &got) != nil || !got.Ferdig || len(got.Errors) != 2 || !strings.Contains(got.Errors[0], "Feil: ugyldig adresse") || !strings.Contains(got.Errors[1], "FEIL: Element") {
		t.Fatalf("want one highlighted Feil line, got %q", txt)
	}
}

func TestListGroupOrdersReadsGroupPage(t *testing.T) {
	srv, _ := newFasade(t, "me")
	_, out := callToolModern(t, srv.routes(), "in", "dolly_list_group_orders", map[string]any{"gruppeId": 42})
	txt, isErr := extractToolText(t, out)
	if isErr || !strings.Contains(txt, `"bestillingId":[7]`) || !strings.Contains(txt, `"antallBestillinger":1`) || strings.Contains(txt, `"feil"`) {
		t.Fatalf("want order ids per ident without statuses, got %q", txt)
	}
}

func TestStopOrderElicitation(t *testing.T) {
	srv, f := newFasade(t, "me")
	call := func(extra map[string]any) map[string]any {
		p := map[string]any{"name": "stop_order", "arguments": map[string]any{"bestillingId": 7}}
		for k, v := range extra {
			p[k] = v
		}
		_, res := callElicit(t, srv, "tools/call", p, formCaps)
		return res
	}
	first := call(nil)
	state, _ := first["requestState"].(string)
	if first["resultType"] != "input_required" || state == "" || f.sent(http.MethodPut) {
		t.Fatalf("first call must ask and stop nothing: %+v", first)
	}
	declined := call(map[string]any{"requestState": state, "inputResponses": answer("accept", false)})
	if f.sent(http.MethodPut) || strings.Contains(modelVisible(declined), "Order 7 stopped") {
		t.Fatal("declined confirmation must not stop")
	}
	state2, _ := call(nil)["requestState"].(string)
	done := call(map[string]any{"requestState": state2, "inputResponses": answer("accept", true)})
	if done["isError"] == true || !f.has(http.MethodPut, "/api/v1/dolly/bestilling/7/stop") {
		t.Fatalf("accepted confirmation must stop: %+v", done)
	}
}

func TestStopOrderRechecksOwnerAtExecution(t *testing.T) {
	srv, f := newFasade(t, "me")
	args := map[string]any{"bestillingId": 7}
	_, out := callToolModern(t, srv.routes(), "in", "stop_order", args)
	tok := previewToken(t, out)
	if tok == "" {
		t.Fatal("no preview token")
	}
	f.mu.Lock()
	f.owner = "someone-else"
	f.mu.Unlock()
	args[confirmTokenKey] = tok
	_, out = callToolModern(t, srv.routes(), "in", "stop_order", args)
	if _, isErr := extractToolText(t, out); !isErr || f.sent(http.MethodPut) {
		t.Fatal("ownership must be checked again before the PUT")
	}
}

func TestStopOrderFailsClosedWithoutGroupID(t *testing.T) {
	srv, f := newFasade(t, "me")
	f.noGroup = true
	out := stopConfirmed(t, srv)
	if txt, isErr := extractToolText(t, out); !isErr || !strings.Contains(txt, "no group") || f.sent(http.MethodPut) {
		t.Fatalf("order without gruppeId must be refused: %q", txt)
	}
}

func TestConfirmationTokenIsBoundToTool(t *testing.T) {
	srv, f := newFasade(t, "me")
	fields := map[string]json.RawMessage{"bestillingId": json.RawMessage("7")}
	if paramsHash("create_order", fields) == paramsHash("stop_order", fields) {
		t.Fatal("params hash must include the tool name")
	}
	tok, _ := srv.confirm.issue(srv.quota.hashUser("Z123456"), paramsHash("create_order", fields), srv.now())
	_, out := callToolModern(t, srv.routes(), "in", "stop_order", map[string]any{"bestillingId": 7, confirmTokenKey: tok})
	if _, isErr := extractToolText(t, out); !isErr || f.sent(http.MethodPut) {
		t.Fatal("a token issued for another tool must not authorize stop_order")
	}
}
