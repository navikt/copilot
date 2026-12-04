package fleetv1

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func testKeys(t *testing.T) *Keys {
	t.Helper()
	k, err := NewKeys([]string{"k1"}, [][]byte{bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func code(err error) string {
	var pe *PublicError
	if errors.As(err, &pe) {
		return pe.Code
	}
	if err == nil {
		return "ok"
	}
	return "other:" + err.Error()
}

// layouts returns the same service semantics over both backend layouts.
func layouts(t *testing.T) map[string]*Service {
	t.Helper()
	k := testKeys(t)
	now := func() time.Time { return t0 }
	sp := splitLayout{newStore(), newStore()}
	un := unifiedLayout{newStore()}
	return map[string]*Service{
		"two-controllers": {Keys: k, Backend: sp.backend, Now: now},
		"one-database":    {Keys: k, Backend: un.backend, Now: now},
	}
}

var sub = SubjectHash("oid-1")

// issue reads the resource and returns a handle with the matching request fields.
func issue(s *Service, env Env, kind, team, name, op, serverRef, fromGen, toGen string) (string, Want, error) {
	h, r, err := s.Handle(context.Background(), sub, env, kind, team, name, op, serverRef, fromGen, toGen)
	if err != nil {
		return "", Want{}, err
	}
	w := Want{Kind: kind, Team: team, Name: name, Op: op, Gen: r.Gen, Digest: r.Digest, FromGen: fromGen, ServerRef: serverRef}
	if toGen != "" {
		w.Gen, w.Digest = toGen, ""
	}
	return h, w, nil
}

// step runs one handle+mutate and returns "<code> rev gen digest live".
func step(t *testing.T, s *Service, env Env, kind, team, name, op, spec, serverRef, fromGen, gen string) (string, string) {
	t.Helper()
	ctx := context.Background()
	h, w, err := issue(s, env, kind, team, name, op, serverRef, fromGen, gen)
	if err != nil {
		return code(err), h
	}
	out, err := s.Mutate(ctx, sub, env, w, h, spec)
	return code(err) + " " + out.Rev + " " + out.Gen + " " + out.Digest + " " + out.Live, h
}

// TestAllMutationsIdenticalAcrossLayouts runs the same names, specs and
// handles through both layouts, in both environments, and requires identical
// outcomes at every step (#3320).
func TestAllMutationsIdenticalAcrossLayouts(t *testing.T) {
	var transcripts = map[string][]string{}
	for name, s := range layouts(t) {
		var tr []string
		add := func(o string, _ string) { tr = append(tr, o) }
		ctx := context.Background()
		for _, env := range []Env{Dev, Prod} {
			for _, nm := range []string{"svc", "svc2"} {
				_, err := s.Create(ctx, env, "mcpserver", "team-a", nm, `{"v":1}`)
				tr = append(tr, "create "+code(err))
			}
			_, err := s.Create(ctx, env, "mcpserver", "team-a", "svc", `{"v":1}`)
			tr = append(tr, "dup "+code(err))
			add(step(t, s, env, "mcpserver", "team-a", "svc", "approve", "", "", "", ""))
			add(step(t, s, env, "mcpserver", "team-a", "svc", "edit", `{"v":2}`, "", "", ""))
			add(step(t, s, env, "mcpserver", "team-a", "svc", "approve", "", "", "", ""))
			add(step(t, s, env, "mcpserver", "team-a", "svc", "rollback", "", "", "2", "1"))
			add(step(t, s, env, "mcpserver", "team-a", "svc", "rollback", "", "", "1", "2"))
			add(step(t, s, env, "mcpserver", "team-a", "svc", "rollback", "", "", "2", "9"))
			add(step(t, s, env, "mcpserver", "team-a", "svc2", "approve", "", "", "", ""))
			for _, nm := range []string{"agent"} {
				_, err := s.Create(ctx, env, "agentprofile", "team-a", nm, `{"cluster":"`+string(env)+`"}`)
				tr = append(tr, "create profile "+code(err))
				add(step(t, s, env, "agentprofile", "team-a", nm, "approve", "", "", "", ""))
				add(step(t, s, env, "agentprofile", "team-a", nm, "grant", "", "svc", "", ""))
				add(step(t, s, env, "agentprofile", "team-a", nm, "grant", "", "svc", "", ""))
				add(step(t, s, env, "agentprofile", "team-a", nm, "ungrant", "", "svc", "", ""))
				add(step(t, s, env, "agentprofile", "team-a", nm, "ungrant", "", "svc", "", ""))
				add(step(t, s, env, "agentprofile", "team-a", nm, "edit", `{"cluster":"x"}`, "", "", ""))
				add(step(t, s, env, "agentprofile", "team-a", nm, "revoke", "", "", "", ""))
			}
			add(step(t, s, env, "mcpserver", "team-a", "svc", "revoke", "", "", "", ""))
			add(step(t, s, env, "mcpserver", "team-a", "svc", "revoke", "", "", "", ""))
			add(step(t, s, env, "agentprofile", "team-a", "agent", "grant", "", "svc", "", ""))
			add(step(t, s, env, "mcpserver", "team-a", "svc", "edit", `{"v":3}`, "", "", ""))
			add(step(t, s, env, "mcpserver", "team-a", "svc", "approve", "", "", "", ""))
			add(step(t, s, env, "mcpserver", "team-a", "svc", "rollback", "", "", "2", "1"))
		}
		transcripts[name] = tr
	}
	a, b := transcripts["two-controllers"], transcripts["one-database"]
	if strings.Join(a, "\n") != strings.Join(b, "\n") {
		t.Fatalf("layouts differ:\n%v\n%v", a, b)
	}
	// controls: the script must reach real successes and real refusals
	joined := strings.Join(a, "\n")
	for _, want := range []string{"ok 2", "stale_precondition", "already_exists", "blocked", "not_found", "invalid_request"} {
		if !strings.Contains(joined, want) {
			t.Errorf("script never produced %q:\n%s", want, joined)
		}
	}
}

// Race cases from the design review: each must fail identically in both layouts.
func TestStaleHandlesRace(t *testing.T) {
	ctx := context.Background()
	for name, s := range layouts(t) {
		for _, env := range []Env{Dev, Prod} {
			_, _ = s.Create(ctx, env, "mcpserver", "t", "svc", `{"v":1}`)
			// (a) approve handle issued, then an edit moves the revision
			hApprove, wApprove, _ := issue(s, env, "mcpserver", "t", "svc", "approve", "", "", "")
			if c, _ := step(t, s, env, "mcpserver", "t", "svc", "edit", `{"v":2}`, "", "", ""); !strings.HasPrefix(c, "ok") {
				t.Fatalf("%s edit: %s", name, c)
			}
			if _, err := s.Mutate(ctx, sub, env, wApprove, hApprove, ""); code(err) != "stale_precondition" {
				t.Errorf("%s/%s: stale approve = %s", name, env, code(err))
			}
			step(t, s, env, "mcpserver", "t", "svc", "approve", "", "", "", "")
			// (b) grant handle used after its server is revoked
			_, _ = s.Create(ctx, env, "agentprofile", "t", "ag", `{}`)
			hG, wG, _ := issue(s, env, "agentprofile", "t", "ag", "grant", "svc", "", "")
			if c, _ := step(t, s, env, "mcpserver", "t", "svc", "revoke", "", "", "", ""); !strings.HasPrefix(c, "ok") {
				t.Fatalf("%s revoke: %s", name, c)
			}
			if _, err := s.Mutate(ctx, sub, env, wG, hG, ""); code(err) != "blocked" {
				t.Errorf("%s/%s: grant after revoke = %s", name, env, code(err))
			}
			// (c) rollback handle issued before revoke is useless after it
			_, _ = s.Create(ctx, env, "mcpserver", "t", "svc3", `{"v":1}`)
			step(t, s, env, "mcpserver", "t", "svc3", "approve", "", "", "", "")
			step(t, s, env, "mcpserver", "t", "svc3", "edit", `{"v":2}`, "", "", "")
			step(t, s, env, "mcpserver", "t", "svc3", "approve", "", "", "", "")
			hB, wB, _ := issue(s, env, "mcpserver", "t", "svc3", "rollback", "", "2", "1")
			step(t, s, env, "mcpserver", "t", "svc3", "revoke", "", "", "", "")
			if _, err := s.Mutate(ctx, sub, env, wB, hB, ""); code(err) != "stale_precondition" {
				t.Errorf("%s/%s: rollback after revoke = %s", name, env, code(err))
			}
		}
	}
}

func TestHandleBindings(t *testing.T) {
	k := testKeys(t)
	base := Claims{Kind: "mcpserver", Env: Prod, Team: "t", Name: "n", Op: "revoke", Gen: "2", Digest: "d", FromGen: "1", ServerRef: "s", Rev: "9", Sub: sub}
	tok, err := k.IssueHandle(base, t0)
	if err != nil {
		t.Fatal(err)
	}
	good := Want{Kind: "mcpserver", Env: Prod, Team: "t", Name: "n", Op: "revoke", Gen: "2", Digest: "d", FromGen: "1", ServerRef: "s"}
	if c, err := k.VerifyHandle(tok, good, sub, t0); err != nil || c.Rev != "9" {
		t.Fatalf("good handle: %v %v", c, err)
	}
	cases := map[string]func(w *Want){
		"env":       func(w *Want) { w.Env = Dev },
		"kind":      func(w *Want) { w.Kind = "agentprofile" },
		"team":      func(w *Want) { w.Team = "u" },
		"name":      func(w *Want) { w.Name = "m" },
		"op":        func(w *Want) { w.Op = "approve" },
		"gen":       func(w *Want) { w.Gen = "3" },
		"digest":    func(w *Want) { w.Digest = "e" },
		"fromGen":   func(w *Want) { w.FromGen = "2" },
		"serverRef": func(w *Want) { w.ServerRef = "x" },
	}
	for n, f := range cases {
		w := good
		f(&w)
		if _, err := k.VerifyHandle(tok, w, sub, t0); code(err) != "action_scope_mismatch" {
			t.Errorf("%s mismatch = %s", n, code(err))
		}
	}
	if _, err := k.VerifyHandle(tok, good, "someone-else", t0); code(err) != "action_scope_mismatch" {
		t.Errorf("sub mismatch = %s", code(err))
	}
	if _, err := k.VerifyHandle(tok, good, "", t0); code(err) != "action_scope_mismatch" {
		t.Errorf("empty sub = %s", code(err))
	}
	exp := good
	exp.Name = "m"
	if _, err := k.VerifyHandle(tok, exp, sub, t0.Add(HandleTTL)); code(err) != "action_scope_mismatch" {
		t.Errorf("expired and mismatched must not reveal expiry: %s", code(err))
	}
	if _, err := k.VerifyHandle(tok, good, sub, t0.Add(HandleTTL)); code(err) != "stale_precondition" {
		t.Errorf("expired = %s", code(err))
	}
	// tamper, truncate, wrong purpose, unknown kid, empty key set
	for n, bad := range map[string]string{"tamper": tok[:len(tok)-2] + "AA", "empty": "", "nodot": "abc", "kid": "zz." + strings.SplitN(tok, ".", 2)[1]} {
		if _, err := k.VerifyHandle(bad, good, sub, t0); code(err) != "action_scope_mismatch" {
			t.Errorf("%s = %s", n, code(err))
		}
	}
	cur, _ := k.IssueCursor(Prod, "mcpserver", "q", sub, "a", t0)
	if _, err := k.VerifyHandle(cur, good, sub, t0); code(err) != "action_scope_mismatch" {
		t.Errorf("cursor accepted as handle: %v", err)
	}
	var none *Keys
	if _, err := none.IssueHandle(base, t0); err == nil {
		t.Error("nil key set issued a handle")
	}
	if _, err := NewKeys(nil, nil); err == nil {
		t.Error("empty key set accepted")
	}
	// payload is not readable: the private revision is sealed
	if raw, _ := base64.RawURLEncoding.DecodeString(strings.SplitN(tok, ".", 2)[1]); bytes.Contains(raw, []byte(`"rev"`)) || bytes.Contains(raw, []byte(sub)) {
		t.Error("payload readable")
	}
	// rotation: old key still verifies, new key issues
	k2, _ := NewKeys([]string{"k2", "k1"}, [][]byte{bytes.Repeat([]byte{8}, 32), bytes.Repeat([]byte{7}, 32)})
	if _, err := k2.VerifyHandle(tok, good, sub, t0); err != nil {
		t.Errorf("rotated key set rejects old handle: %v", err)
	}
	if nt, _ := k2.IssueHandle(base, t0); !strings.HasPrefix(nt, "k2.") {
		t.Error("new handles must use the newest key")
	}
}

func TestCursorBindings(t *testing.T) {
	k := testKeys(t)
	tok, _ := k.IssueCursor(Dev, "mcpserver", "q1", sub, "after-x", t0)
	if a, err := k.OpenCursor(tok, Dev, "mcpserver", "q1", sub, t0); err != nil || a != "after-x" {
		t.Fatalf("%v %v", a, err)
	}
	for n, f := range map[string]func() error{
		"env":    func() error { _, e := k.OpenCursor(tok, Prod, "mcpserver", "q1", sub, t0); return e },
		"kind":   func() error { _, e := k.OpenCursor(tok, Dev, "agentprofile", "q1", sub, t0); return e },
		"query":  func() error { _, e := k.OpenCursor(tok, Dev, "mcpserver", "q2", sub, t0); return e },
		"sub":    func() error { _, e := k.OpenCursor(tok, Dev, "mcpserver", "q1", "other", t0); return e },
		"expiry": func() error { _, e := k.OpenCursor(tok, Dev, "mcpserver", "q1", sub, t0.Add(HandleTTL)); return e },
		"junk":   func() error { _, e := k.OpenCursor("x.y", Dev, "mcpserver", "q1", sub, t0); return e },
	} {
		if code(f()) != "invalid_cursor" {
			t.Errorf("%s = %s", n, code(f()))
		}
	}
	h, _ := k.IssueHandle(Claims{Kind: "mcpserver", Env: Dev, Sub: sub}, t0)
	if _, err := k.OpenCursor(h, Dev, "mcpserver", "", sub, t0); err == nil {
		t.Error("handle accepted as cursor")
	}
}

func TestParseEnvAndCluster(t *testing.T) {
	for _, s := range []string{"", "dev", "prod-gcp ", "PROD-GCP", "http://x", "dev-gcp/../prod-gcp"} {
		if _, err := ParseEnv(s); code(err) != "invalid_environment" {
			t.Errorf("%q accepted", s)
		}
	}
	if e, err := ParseEnv("prod-gcp"); err != nil || e != Prod {
		t.Error("prod-gcp rejected")
	}
	if CheckProfileCluster(Prod, "dev-gcp") == nil || CheckProfileCluster(Dev, "dev-gcp") != nil || CheckProfileCluster("", "") == nil {
		t.Error("cluster rule")
	}
	s := &Service{Keys: testKeys(t), Backend: func(Env) Backend { return nil }, Now: func() time.Time { return t0 }}
	if _, err := s.Create(context.Background(), "evil", "mcpserver", "t", "n", ""); code(err) != "invalid_environment" {
		t.Error("service accepted bad env")
	}
	if _, err := s.Create(context.Background(), Dev, "mcpserver", "t", "n", ""); code(err) != "dependency_unavailable" {
		t.Error("nil backend must be unavailable")
	}
}

func TestReasonMapCoversReasonsJSON(t *testing.T) {
	raw, err := os.ReadFile("../api/reasons.json")
	if err != nil {
		t.Fatal(err)
	}
	var all []string
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		_, m := reasonMap[r]
		if m == notReachable[r] {
			t.Errorf("reason %s must be in exactly one of reasonMap and notReachable", r)
		}
		if notReachable[r] && MapReason(r).Code != "dependency_unavailable" {
			t.Errorf("not-reachable %s must fail closed", r)
		}
	}
	for r := range reasonMap {
		found := false
		for _, a := range all {
			found = found || a == r
		}
		if !found {
			t.Errorf("reasonMap has unknown reason %s", r)
		}
	}
	if MapReason("SomethingNew").Status != 503 {
		t.Error("unknown reason must be 503")
	}
	want := map[string]string{"StaleResourceVersion": "stale_precondition", "AlreadyExists": "already_exists", "RegistryNameTaken": "registry_name_taken", "ContentBlocked": "blocked", "Expired": "approval_expired"}
	for r, c := range want {
		if MapReason(r).Code != c {
			t.Errorf("%s -> %s", r, MapReason(r).Code)
		}
	}
}

func TestMapReasonUnknownClient(t *testing.T) {
	got := MapReason("UnknownClient")
	if got.Status != 503 || got.Code != "dependency_unavailable" || len(got.Causes) != 0 {
		t.Fatalf("UnknownClient mapped to %+v, want 503 dependency_unavailable with no causes", got)
	}
}

func item(e Env, n int) Item { return Item{e, json.RawMessage(strings.Repeat("x", n))} }

func TestEnvelope(t *testing.T) {
	ok := func(e Env) Answer { return Answer{Env: e, State: OK, Items: []Item{item(e, 3)}} }
	nf := func(e Env) Answer { return Answer{Env: e, State: NotFound} }
	un := func(e Env) Answer { return Answer{Env: e, State: Unavailable, Code: "dependency_unavailable"} }
	fb := func(e Env) Answer { return Answer{Env: e, State: Forbidden} }
	cases := []struct {
		name         string
		a            []Answer
		list, detail int
		complete     bool
		items        int
	}{
		{"both ok", []Answer{ok(Dev), ok(Prod)}, 200, 200, true, 2},
		{"prod ok dev down", []Answer{un(Dev), ok(Prod)}, 200, 200, false, 1},
		{"notFound+unavailable", []Answer{nf(Dev), un(Prod)}, 503, 503, false, 0},
		{"all notFound", []Answer{nf(Dev), nf(Prod)}, 200, 404, true, 0},
		{"all unavailable", []Answer{un(Dev), un(Prod)}, 503, 503, false, 0},
		{"forbidden+notFound", []Answer{fb(Dev), nf(Prod)}, 200, 404, true, 0},
		{"all forbidden", []Answer{fb(Dev), fb(Prod)}, 200, 403, true, 0},
		{"forbidden+ok", []Answer{fb(Dev), ok(Prod)}, 200, 200, true, 1},
		{"forbidden+unavailable", []Answer{fb(Dev), un(Prod)}, 503, 503, false, 0},
	}
	for _, c := range cases {
		e := Merge(c.a)
		if e.ListStatus() != c.list {
			t.Errorf("%s list = %d", c.name, e.ListStatus())
		}
		if e.DetailStatus() != c.detail || e.Complete != c.complete || len(e.Items) != c.items {
			t.Errorf("%s: detail=%d complete=%v items=%d", c.name, e.DetailStatus(), e.Complete, len(e.Items))
		}
	}
	// an empty ok list is valid and complete
	e := Merge([]Answer{{Env: Dev, State: OK}, {Env: Prod, State: OK}})
	if e.ListStatus() != 200 || !e.Complete || e.Items == nil {
		t.Error("empty ok list")
	}
	// two answers for one environment: none is trusted, one unavailable result, no items
	dupe := Answer{Env: Dev, State: OK, Items: []Item{item(Dev, 1)}}
	e = Merge([]Answer{dupe, dupe})
	if len(e.Results) != 1 || e.Results[0].State != Unavailable || len(e.Items) != 0 || e.Complete {
		t.Errorf("duplicate answers: %+v", e)
	}
	// a plane that speaks for the other environment is dropped and marked unavailable
	e = Merge([]Answer{{Env: Dev, State: OK, Items: []Item{item(Prod, 1)}}, ok(Prod)})
	if len(e.Items) != 1 || e.Items[0].Environment != Prod || e.Results[0].State != Unavailable || e.Complete {
		t.Errorf("cross-environment item leaked: %+v", e)
	}
	// more pages means incomplete
	e = Merge([]Answer{{Env: Dev, State: OK, Next: "c"}})
	if e.Complete || e.Results[0].NextCursor != "c" {
		t.Error("nextCursor must make the answer incomplete")
	}
	if Merge([]Answer{{Env: "evil", State: OK}}).Results[0].State != Unavailable {
		t.Error("unknown env must be unavailable")
	}
	if e := Merge([]Answer{nf(Dev), un(Prod)}).WithError(); e.Error == nil || e.Error.Code != "dependency_unavailable" {
		t.Error("aggregate error")
	}
}

func TestCutPage(t *testing.T) {
	items := []Item{item(Dev, 10), item(Dev, 10), item(Dev, 10)}
	if p, more, bad := CutPage(items, 0, 25); len(p) != 2 || !more || bad != nil {
		t.Errorf("byte cut: %d %v %v", len(p), more, bad)
	}
	if p, more, _ := CutPage(items, 2, 1000); len(p) != 2 || !more {
		t.Errorf("limit cut: %d %v", len(p), more)
	}
	if p, more, _ := CutPage(items, 3, 1000); len(p) != 3 || more {
		t.Error("exact fit must not page")
	}
	if _, _, bad := CutPage(items, 1, 5); bad == nil || bad.Code != "item_too_large" {
		t.Error("oversize item")
	}
	if ClampLimit(10_000) != MaxLimit || ClampLimit(-1) != DefaultLimit {
		t.Error("clamp")
	}
	many := make([]Item, MaxLimit+5)
	for i := range many {
		many[i] = item(Dev, 1)
	}
	if p, more, _ := CutPage(many, 10_000, MaxPageBytes); len(p) != MaxLimit || !more {
		t.Errorf("max limit: %d", len(p))
	}
}

func TestApprovalRule(t *testing.T) {
	if r := ApprovalRule(Dev, true); !r.AutoPublish || r.NeedsPlatformApproval {
		t.Error("dev escalating change must still self-publish")
	}
	if r := ApprovalRule(Prod, false); !r.AutoPublish {
		t.Error("prod no-new-access must auto-publish")
	}
	if r := ApprovalRule(Prod, true); r.AutoPublish || !r.NeedsPlatformApproval || !r.SelfApprovalAllowed {
		t.Error("prod escalation")
	}
	if r := ApprovalRule("evil", false); r != (Rule{}) {
		t.Error("unknown env must allow nothing")
	}
}

// TestWireFixtures pins the public JSON shapes (testdata/v1). Run with
// -update to rewrite them; a shape change must show up in the diff.
func TestWireFixtures(t *testing.T) {
	srv := func(e Env) Item {
		d, _ := json.Marshal(Server{Environment: e, Team: "team-a", Name: "svc", Spec: json.RawMessage(`{"v":1}`), Status: json.RawMessage(`{"phase":"Published"}`), Precondition: "k1.opaque"})
		return Item{Environment: e, Data: d}
	}
	ex, _ := json.Marshal(GrantExcerpt{Environment: Prod, Team: "team-a", Name: "agent", Grant: GrantState{ServerRef: "svc", State: "active"}})
	prof, _ := json.Marshal(Profile{Environment: Dev, Team: "team-a", Name: "agent", Spec: json.RawMessage(`{"identity":{"cluster":"dev-gcp"}}`), Status: json.RawMessage(`{}`)})
	un := Answer{Env: Dev, State: Unavailable, Code: "dependency_unavailable"}
	fixtures := map[string]any{
		"read-ok.json":               Merge([]Answer{{Env: Dev, State: OK, Items: []Item{srv(Dev)}}, {Env: Prod, State: OK, Items: []Item{srv(Prod)}}}),
		"read-partial.json":          Merge([]Answer{un, {Env: Prod, State: OK, Items: []Item{srv(Prod)}, Next: "k1.next"}}),
		"read-detail-503.json":       Merge([]Answer{un, {Env: Prod, State: NotFound}}).WithError(),
		"read-detail-403-mixed.json": Merge([]Answer{{Env: Dev, State: Forbidden}, {Env: Prod, State: NotFound}}).WithError(),
		"error-stale.json":           map[string]any{"error": MapReason("StaleResourceVersion")},
		"error-registry-name.json":   map[string]any{"error": MapReason("RegistryNameTaken")},
		"error-blocked.json":         map[string]any{"error": MapReason("ContentBlocked")},
		"error-already-exists.json":  map[string]any{"error": MapReason("AlreadyExists")},
		"view-profile.json":          json.RawMessage(prof),
		"view-grant-excerpt.json":    json.RawMessage(ex),
	}
	for name, v := range fixtures {
		got, _ := json.MarshalIndent(v, "", "  ")
		got = append(got, '\n')
		path := "../../testdata/v1/" + name
		if *update {
			if err := os.MkdirAll("../../testdata/v1", 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, got, 0o600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path) //nolint:gosec // fixed fixture names
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s differs (run go test -update): %v\n%s", name, err, got)
		}
	}
}

var update = flag.Bool("update", false, "rewrite testdata/v1")

func TestMergeFailsClosedOnBadAnswers(t *testing.T) {
	if r := Merge([]Answer{{Env: Dev, State: "weird"}}).Results[0]; r.State != Unavailable {
		t.Error("unknown state")
	}
	for _, order := range [][2]State{{OK, Forbidden}, {Forbidden, OK}, {OK, OK}} {
		e := Merge([]Answer{{Env: Dev, State: order[0], Items: []Item{item(Dev, 1)}, Next: "c"}, {Env: Dev, State: order[1], Items: []Item{item(Dev, 1)}}, {Env: Prod, State: OK, Items: []Item{item(Prod, 1)}}})
		if len(e.Results) != 2 || e.Results[0].State != Unavailable || e.Results[0].NextCursor != "" || len(e.Items) != 1 || e.Items[0].Environment != Prod || e.Complete {
			t.Errorf("duplicate environment %v: %+v", order, e)
		}
	}
	if Merge(nil).ListStatus() != 503 {
		t.Error("no answers must be 503")
	}
	if a := TooLarge(Dev, "mcpserver", "n"); a.State != Unavailable || a.Code != "item_too_large" {
		t.Error("TooLarge")
	}
	k := testKeys(t)
	s := &Service{Keys: k, Backend: layouts(t)["one-database"].Backend, Now: func() time.Time { return t0 }}
	if _, _, err := s.Handle(context.Background(), "oid-1", Dev, "mcpserver", "t", "n", "approve", "", "", ""); code(err) != "action_scope_mismatch" {
		t.Error("raw oid accepted as sub")
	}
	if _, err := NewKeys([]string{"a", "a"}, [][]byte{bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)}); err == nil {
		t.Error("duplicate kid")
	}
	if code(publicErr(fmt.Errorf("w: %w", ReasonError("AlreadyExists")))) != "already_exists" {
		t.Error("wrapped reason")
	}
}
