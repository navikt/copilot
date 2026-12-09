package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const (
	gatewayID  = "11111111-1111-1111-1111-111111111111"
	registryID = "22222222-2222-2222-2222-222222222222"
)

const (
	testAud = "99999999-9999-4999-8999-999999999999"
	testIss = "https://login.microsoftonline.com/62366534-1ec3-4962-8869-9b5535279d0b/v2.0"
)

// withAudIss adds the default aud and iss to every active Texas answer that
// does not set them, so a test can still set, null or change them itself.
func withAudIss(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		body := rec.Body.Bytes()
		var m map[string]any
		if rec.Code == http.StatusOK && len(body) < 1<<16 && json.Unmarshal(body, &m) == nil {
			// "omit" leaves the claim out of the answer altogether.
			for k, def := range map[string]string{"aud": testAud, "iss": testIss} {
				switch v, ok := m[k]; {
				case !ok:
					m[k] = def
				case v == "omit":
					delete(m, k)
				}
			}
			body, _ = json.Marshal(m)
		}
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(body)
	})
}

// fakeTexas treats the token as the azp of an active app token, with special
// tokens for the other outcomes.
func fakeTexas(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(withAudIss(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Token string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch in.Token {
		case "texas-500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"active":true,"idtyp":"app","azp":"` + gatewayID + `"}`))
		case "texas-garbage":
			_, _ = w.Write([]byte("{not json"))
		case "texas-trailing":
			_, _ = w.Write([]byte(`{"active":true,"idtyp":"app","azp":"` + gatewayID + `"}not-json`))
		case "texas-oversize":
			_, _ = w.Write([]byte(`{"active":true,"idtyp":"app","azp":"` + gatewayID + `"}` + strings.Repeat(" ", 1<<20)))
		case "inactive":
			_, _ = w.Write([]byte(`{"active":false,"idtyp":"app","azp":"` + gatewayID + `"}`))
		case "app-with-ident":
			_, _ = w.Write([]byte(`{"active":true,"idtyp":"app","azp":"44444444-4444-4444-4444-444444444444","NAVident":"A111111"}`))
		case "user-token":
			_, _ = w.Write([]byte(`{"active":true,"azp":"` + gatewayID + `","NAVident":"Z999999"}`))
		default:
			// "claims:<json>" returns exactly those claims, marked active.
			if raw, ok := strings.CutPrefix(in.Token, "claims:"); ok {
				claims := map[string]any{}
				_ = json.Unmarshal([]byte(raw), &claims)
				claims["active"] = true
				_ = json.NewEncoder(w).Encode(claims)
				return
			}
			// "user:<azp>:<NAVident>[:<preferred_username>]" is a person's token
			// obtained by <azp>. Without a fourth part preferred_username is the
			// NAVident, so test team lists can key on it; an empty fourth part
			// leaves the claim out.
			// A fifth part sets oid (empty: no oid); otherwise oid follows from the NAVident.
			if parts := strings.Split(in.Token, ":"); len(parts) >= 3 && len(parts) <= 5 && parts[0] == "user" {
				claims := map[string]any{"active": true, "azp": parts[1], "NAVident": parts[2], "preferred_username": parts[2], "tid": testTenant, "oid": testOid(parts[2])}
				if len(parts) == 5 {
					claims["oid"] = parts[4]
					if parts[4] == "" {
						delete(claims, "oid")
					}
				}
				if len(parts) >= 4 {
					claims["preferred_username"] = parts[3]
					if parts[3] == "" {
						delete(claims, "preferred_username")
					}
				}
				_ = json.NewEncoder(w).Encode(claims)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"active": true, "idtyp": "app", "azp": in.Token})
		}
	})))
	t.Cleanup(srv.Close)
	return srv
}

// testOid is a stable fake Entra oid per NAVident.
func testOid(ident string) string {
	if ident == "" {
		return ""
	}
	return fmt.Sprintf("00000000-0000-4000-8000-%06x%06s", ident[0], ident[1:])
}

func testAuthz(t *testing.T) *Authz {
	t.Helper()
	a, err := newAuthz(fakeTexas(t).URL, gatewayID, registryID, testAud, testIss)
	if err != nil {
		t.Fatal(err)
	}
	a.homeTenant = testTenant
	return a
}

func TestAuthzTexasFailures(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	deadAuthz, err := newAuthz(down.URL, gatewayID, registryID, testAud, testIss)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		a   *Authz
		tok string
	}{
		"texas 500":      {testAuthz(t), "texas-500"},
		"texas garbage":  {testAuthz(t), "texas-garbage"},
		"texas trailing": {testAuthz(t), "texas-trailing"},
		"texas oversize": {testAuthz(t), "texas-oversize"},
		"texas down":     {deadAuthz, gatewayID},
	}
	for name, c := range cases {
		reached := false
		h := c.a.Require(func(http.ResponseWriter, *http.Request) { reached = true }, CallerGateway)
		req := httptest.NewRequest(http.MethodGet, "/internal/v1/snapshots/routes", nil)
		req.Header.Set("Authorization", "Bearer "+c.tok)
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != http.StatusServiceUnavailable || reached {
			t.Errorf("%s: got %d reached=%v, want 503 and no data", name, rec.Code, reached)
		}
	}
}

func TestNewAuthzFailsClosed(t *testing.T) {
	for name, args := range map[string][3]string{
		"no endpoint":     {"", gatewayID, registryID},
		"bad endpoint":    {"ftp://x", gatewayID, registryID},
		"no gateway id":   {"http://texas", "", registryID},
		"no registry id":  {"http://texas", gatewayID, ""},
		"same client ids": {"http://texas", gatewayID, gatewayID},
	} {
		if _, err := newAuthz(args[0], args[1], args[2], testAud, testIss); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

const testTenant = "62366534-1ec3-4962-8869-9b5535279d0b"

// Person routes take member accounts of the home tenant only. A claim that is
// missing or unexpected is refused like a guest.
func TestUserRefusesGuests(t *testing.T) {
	a := testAuthz(t)
	tok := func(extra string) string {
		return `claims:{"azp":"` + adminID + `","NAVident":"A111111","preferred_username":"kari.nordmann@example.com"` + extra + `}`
	}
	cases := map[string]struct {
		tok string
		ok  bool
	}{
		"member, acct 0":        {tok(`,"acct":0,"tid":"` + testTenant + `"`), true},
		"member, no acct":       {tok(`,"tid":"` + testTenant + `"`), true},
		"member, idtyp user":    {tok(`,"idtyp":"user","tid":"` + testTenant + `"`), true},
		"guest, acct 1":         {tok(`,"acct":1,"tid":"` + testTenant + `"`), false},
		"acct unexpected":       {tok(`,"acct":2,"tid":"` + testTenant + `"`), false},
		"no acct, no tid":       {tok(``), false},
		"no acct, other tenant": {tok(`,"tid":"00000000-0000-4000-8000-000000000001"`), false},
		"idtyp unexpected":      {tok(`,"idtyp":"device","tid":"` + testTenant + `"`), false},
		"no acct, #EXT# upn":    {`claims:{"azp":"` + adminID + `","NAVident":"A111111","tid":"` + testTenant + `","preferred_username":"kari_example.com#ext#@nav.onmicrosoft.com"}`, false},
	}
	for name, c := range cases {
		_, _, err := a.User(context.Background(), "Bearer "+c.tok, adminID)
		if (err == nil) != c.ok {
			t.Errorf("%s: err %v, want ok=%v", name, err, c.ok)
		}
	}
	a.homeTenant = ""
	if _, _, err := a.User(context.Background(), "Bearer "+tok(`,"tid":"`+testTenant+`"`), adminID); err == nil {
		t.Error("no home tenant configured: want refusal")
	}
}

func TestClientIDFromEnv(t *testing.T) {
	t.Setenv("NAIS_CLUSTER_NAME", "prod-gcp")
	t.Setenv("FLEET_GATEWAY_CLIENT_ID", "explicit")
	t.Setenv("AZURE_APP_PRE_AUTHORIZED_APPS", `[{"name":"dev-gcp:copilot:fleet-gateway","clientId":"wrong-cluster"},{"name":"prod-gcp:other:fleet-gateway","clientId":"wrong-ns"},{"name":"prod-gcp:copilot:fleet-gateway","clientId":"injected"}]`)
	if id, err := ClientIDFromEnv("FLEET_GATEWAY_CLIENT_ID", "fleet-gateway"); err != nil || id != "injected" {
		t.Fatalf("got %q, %v; want injected", id, err)
	}
	// Not pre-authorized: explicit var.
	t.Setenv("MCP_REGISTRY_CLIENT_ID", "explicit-reg")
	if id, _ := ClientIDFromEnv("MCP_REGISTRY_CLIENT_ID", "mcp-registry"); id != "explicit-reg" {
		t.Fatalf("got %q, want explicit-reg", id)
	}
	// Missing from both: empty, which newAuthz refuses.
	t.Setenv("MCP_REGISTRY_CLIENT_ID", "")
	if id, _ := ClientIDFromEnv("MCP_REGISTRY_CLIENT_ID", "mcp-registry"); id != "" {
		t.Fatalf("got %q, want empty", id)
	}
	t.Setenv("AZURE_APP_PRE_AUTHORIZED_APPS", "{not json")
	if _, err := ClientIDFromEnv("FLEET_GATEWAY_CLIENT_ID", "fleet-gateway"); err == nil {
		t.Fatal("bad JSON: want error")
	}
}

const extraAdminID = "55555555-5555-5555-5555-555555555555"

func TestAdminClientSet(t *testing.T) {
	a := testAuthz(t)
	if err := a.WithAdmins(extraAdminID); err != nil {
		t.Fatal(err)
	}
	const unknownID = "66666666-6666-6666-6666-666666666666"
	appToken := `claims:{"azp":"` + extraAdminID + `","idtyp":"app","NAVident":"A111111","preferred_username":"A111111","oid":"` + testOid("A111111") + `","acct":0}`
	for _, tc := range []struct {
		name, primary, token string
		delegated, userOK    bool
		wantOrdererAZP       string
	}{
		{"primary", adminID, userTok("A111111"), false, true, adminID},
		{"extra", adminID, "user:" + extraAdminID + ":A111111", false, false, extraAdminID},
		{"extra on delegated route", adminID, "user:" + extraAdminID + ":A111111", true, false, extraAdminID},
		{"unknown", adminID, "user:" + unknownID + ":A111111", false, false, ""},
		{"delegated agent", adminID, "user:" + unknownID + ":A111111", true, false, unknownID},
		{"app token", adminID, appToken, true, false, ""},
		{"no primary", "", "user:" + extraAdminID + ":A111111", true, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			header := "Bearer " + tc.token
			_, _, err := a.User(ctx, header, tc.primary)
			if tc.userOK && err != nil || !tc.userOK && !errors.Is(err, ErrUnauthorized) {
				t.Errorf("User: got %v, want authorized=%t", err, tc.userOK)
			}
			_, _, _, azp, _, _, err := a.Orderer(ctx, header, tc.primary, tc.delegated)
			if tc.wantOrdererAZP == "" {
				if !errors.Is(err, ErrUnauthorized) {
					t.Errorf("Orderer: got %v, want unauthorized", err)
				}
			} else if err != nil || azp != tc.wantOrdererAZP {
				t.Errorf("Orderer: got azp=%q, err=%v; want azp=%q", azp, err, tc.wantOrdererAZP)
			}
		})
	}
}

func TestWithAdminsRejectsInvalidIDs(t *testing.T) {
	a := testAuthz(t)
	for name, id := range map[string]string{"empty": "", "gateway": gatewayID, "registry": registryID} {
		t.Run(name, func(t *testing.T) {
			if err := a.WithAdmins(id); err == nil {
				t.Fatal("expected invalid admin id to be rejected")
			}
		})
	}
	// The runtime allowlist asks KnownClient, so an admin id cannot also be a runtime client.
	if err := a.WithAdmins(extraAdminID); err != nil {
		t.Fatal(err)
	}
	if !a.KnownClient(extraAdminID) {
		t.Fatal("an admin client must count as a known client")
	}
}

func TestCheckUserRejectsExtra(t *testing.T) {
	a := testAuthz(t)
	if err := a.WithAdmins(extraAdminID, adminID); err != nil {
		t.Fatal(err)
	}
	claims := func(azp string) *TokenClaims {
		return &TokenClaims{Active: true, Azp: azp, NAVident: "A111111", Email: "A111111", Tid: testTenant}
	}
	if _, _, err := a.checkUser(claims(extraAdminID), adminID, false); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("checkUser(extra, allowExtra=false): got %v, want ErrUnauthorized", err)
	}
	if _, _, err := a.checkUser(claims(extraAdminID), adminID, true); err != nil {
		t.Errorf("checkUser(extra, allowExtra=true): got %v, want nil", err)
	}
	if _, _, err := a.checkUser(claims(adminID), adminID, false); err != nil {
		t.Errorf("checkUser(primary, allowExtra=false): got %v, want nil", err)
	}
	if _, _, err := a.checkUser(claims(adminID), "", false); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("checkUser(primary, empty primary, allowExtra=false): got %v, want ErrUnauthorized", err)
	}
	if !a.IsExtraAdmin(adminID, extraAdminID) {
		t.Error("IsExtraAdmin(primary, extra): want true")
	}
	if a.IsExtraAdmin(adminID, adminID) {
		t.Error("IsExtraAdmin(primary, primary): want false")
	}
	if a.IsExtraAdmin(adminID, "66666666-6666-6666-6666-666666666666") {
		t.Error("IsExtraAdmin(primary, unknown): want false")
	}
}

func TestExtraAdminClientIDsFromEnv(t *testing.T) {
	const entry = `[{"name":"prod-gcp:copilot:my-copilot","clientId":"` + extraAdminID + `"}]`
	for _, tc := range []struct {
		name, cluster, apps string
		want                []string
		wantErr             bool
	}{
		{"dev with entry", "dev-gcp", entry, []string{extraAdminID}, false},
		{"dev without entry", "dev-gcp", `[{"name":"prod-gcp:other:my-copilot","clientId":"wrong-namespace"}]`, nil, true},
		{"dev with no list", "dev-gcp", ``, nil, true},
		{"dev with client id not a UUID", "dev-gcp", `[{"name":"prod-gcp:copilot:my-copilot","clientId":"not-a-uuid"}]`, nil, true},
		{"dev with uppercase UUID", "dev-gcp", `[{"name":"prod-gcp:copilot:my-copilot","clientId":"` + "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA" + `"}]`, nil, true},
		{"dev with conflicting duplicates", "dev-gcp", `[{"name":"prod-gcp:copilot:my-copilot","clientId":"` + extraAdminID + `"},{"name":"prod-gcp:copilot:my-copilot","clientId":"66666666-6666-4666-8666-666666666666"}]`, nil, true},
		{"dev with identical duplicates", "dev-gcp", `[{"name":"prod-gcp:copilot:my-copilot","clientId":"` + extraAdminID + `"},{"name":"prod-gcp:copilot:my-copilot","clientId":"` + extraAdminID + `"}]`, []string{extraAdminID}, false},
		{"dev with malformed JSON", "dev-gcp", `{not json`, nil, true},
		{"prod with entry", "prod-gcp", entry, nil, false},
		{"prod without list", "prod-gcp", ``, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AZURE_APP_PRE_AUTHORIZED_APPS", tc.apps)
			got, err := ExtraAdminClientIDsFromEnv(tc.cluster)
			if (err != nil) != tc.wantErr || !slices.Equal(got, tc.want) {
				t.Errorf("got %v, %v; want %v, error=%v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestWithAdminsRejectsDuplicateID(t *testing.T) {
	a := testAuthz(t)
	if err := a.WithAdmins(adminID, adminID); err == nil {
		t.Fatal("an extra id equal to the primary id must refuse startup")
	}
}

// Texas answers "active" for a token minted for another app or tenant, and
// the receiver must refuse it itself. Each case breaks exactly one check.
func TestIntrospectChecksAudAndIssItself(t *testing.T) {
	a := testAuthz(t)
	person := func(extra string) string {
		return `claims:{"azp":"` + gatewayID + `","NAVident":"A111111","preferred_username":"a@example.com","tid":"` + testTenant + `","oid":"` + testOid("A111111") + `"` + extra + `}`
	}
	cases := map[string]struct {
		tok string
		ok  bool
	}{
		"matching string aud and iss": {person(`,"aud":"` + testAud + `","iss":"` + testIss + `"`), true},
		"aud as array":                {person(`,"aud":["other","` + testAud + `"]`), true},
		"wrong aud":                   {person(`,"aud":"` + gatewayID + `"`), false},
		"wrong aud in array":          {person(`,"aud":["other"]`), false},
		"aud prefix only":             {person(`,"aud":"` + testAud + `x"`), false},
		"aud missing":                 {person(`,"aud":"omit"`), false},
		"aud null":                    {person(`,"aud":null`), false},
		"aud array with null":         {person(`,"aud":[null,"` + testAud + `"]`), false},
		"aud empty":                   {person(`,"aud":""`), false},
		"aud empty array":             {person(`,"aud":[]`), false},
		"aud wrong type":              {person(`,"aud":5`), false},
		"wrong iss":                   {person(`,"iss":"https://login.microsoftonline.com/other/v2.0"`), false},
		"iss missing":                 {person(`,"iss":"omit"`), false},
		"iss null":                    {person(`,"iss":null`), false},
		"iss empty":                   {person(`,"iss":""`), false},
	}
	for name, c := range cases {
		_, err := a.Introspect(context.Background(), "Bearer "+c.tok)
		if (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrUnauthorized)) {
			t.Errorf("%s: err %v, want ok=%v and ErrUnauthorized when refused", name, err, c.ok)
		}
	}
}

// Every guard that reads a token goes through Introspect, so each answers 401.
func TestEveryGuardRefusesWrongAudAndIss(t *testing.T) {
	a := testAuthz(t)
	for _, extra := range []string{`,"aud":"other"`, `,"iss":"other"`, `,"aud":"omit"`, `,"iss":"omit"`} {
		app := `claims:{"idtyp":"app","azp":"` + gatewayID + `"` + extra + `}`
		req := httptest.NewRequest(http.MethodGet, "/internal/v1/snapshots/routes", nil)
		req.Header.Set("Authorization", "Bearer "+app)
		rec := httptest.NewRecorder()
		a.Require(func(http.ResponseWriter, *http.Request) { t.Error("handler reached") }, CallerGateway)(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("Require %s: got %d, want 401", extra, rec.Code)
		}
		person := `claims:{"azp":"` + gatewayID + `","NAVident":"A111111","preferred_username":"a@example.com","tid":"` + testTenant + `","oid":"` + testOid("A111111") + `"` + extra + `}`
		if _, _, err := a.User(context.Background(), "Bearer "+person, gatewayID); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("User %s: %v, want ErrUnauthorized", extra, err)
		}
		if _, _, _, _, _, _, err := a.Orderer(context.Background(), "Bearer "+person, gatewayID, false); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("Orderer %s: %v, want ErrUnauthorized", extra, err)
		}
	}
}

func TestNewAuthzFromEnvNeedsAudAndIss(t *testing.T) {
	set := func(aud, iss string) {
		t.Setenv("NAIS_TOKEN_INTROSPECTION_ENDPOINT", "http://texas")
		t.Setenv("AZURE_APP_PRE_AUTHORIZED_APPS", "")
		t.Setenv("FLEET_GATEWAY_CLIENT_ID", gatewayID)
		t.Setenv("MCP_REGISTRY_CLIENT_ID", registryID)
		t.Setenv("AZURE_APP_CLIENT_ID", aud)
		t.Setenv("AZURE_OPENID_CONFIG_ISSUER", iss)
	}
	for name, c := range map[string][2]string{"no aud": {"", testIss}, "no iss": {testAud, ""}, "blank aud": {"  ", testIss}} {
		set(c[0], c[1])
		if _, err := NewAuthzFromEnv(); err == nil {
			t.Errorf("%s: want startup error", name)
		}
	}
	set(testAud, testIss)
	if _, err := NewAuthzFromEnv(); err != nil {
		t.Errorf("complete config: %v", err)
	}
}

func TestWithRuntimeGateway(t *testing.T) {
	const rtID = "55555555-5555-4555-8555-555555555555"
	for _, tc := range []struct {
		name, id, cluster string
		admins            []string
		ok                bool
	}{
		{"dev", rtID, "dev-gcp", nil, true},
		{"empty adds nothing", "", "prod-gcp", nil, true},
		{"prod refused", rtID, "prod-gcp", nil, false},
		{"no cluster refused", rtID, "", nil, false},
		{"not a uuid", "fleet-gateway-runtime", "dev-gcp", nil, false},
		{"upper case", "55555555-5555-4555-8555-55555555555A", "dev-gcp", nil, false},
		{"equals gateway", gatewayID, "dev-gcp", nil, false},
		{"equals registry", registryID, "dev-gcp", nil, false},
		{"equals admin", rtID, "dev-gcp", []string{rtID}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testAuthz(t)
			if err := a.WithAdmins(tc.admins...); err != nil {
				t.Fatal(err)
			}
			err := a.WithRuntimeGateway(tc.id, tc.cluster)
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
			got, _ := a.caller(context.Background(), "Bearer "+rtID)
			if want := map[bool]string{true: CallerRuntimeGateway, false: ""}[tc.ok && tc.id != ""]; got != want {
				t.Errorf("caller = %q, want %q", got, want)
			}
			// A refused id must leave the existing mapping alone.
			for id, want := range map[string]string{gatewayID: CallerGateway, registryID: CallerRegistry} {
				if got, _ := a.caller(context.Background(), "Bearer "+id); got != want {
					t.Errorf("%s now maps to %q, want %q", id, got, want)
				}
			}
		})
	}
}

func TestRequirePutsCallerInContext(t *testing.T) {
	const rtID = "55555555-5555-4555-8555-555555555555"
	a := testAuthz(t)
	if err := a.WithRuntimeGateway(rtID, "dev-gcp"); err != nil {
		t.Fatal(err)
	}
	var seen string
	h := a.Require(func(_ http.ResponseWriter, r *http.Request) { seen = CallerFrom(r.Context()) }, CallerGateway, CallerRuntimeGateway)
	for token, want := range map[string]string{gatewayID: CallerGateway, rtID: CallerRuntimeGateway} {
		seen = ""
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		h(httptest.NewRecorder(), r)
		if seen != want {
			t.Errorf("token %s: CallerFrom = %q, want %q", token, seen, want)
		}
	}
	if got := CallerFrom(context.Background()); got != "" {
		t.Errorf("CallerFrom outside Require = %q, want empty", got)
	}
}

// An unset operator group refuses everyone, even a token whose groups claim holds an empty string.
func TestOperatorEmptyGroupIDFailsClosed(t *testing.T) {
	a := testAuthz(t)
	const admin, group = "44444444-4444-4444-4444-444444444444", "77777777-7777-4777-8777-777777777777"
	claims, _ := json.Marshal(map[string]any{"azp": admin, "NAVident": "O777777", "preferred_username": "O777777", "tid": testTenant, "oid": testOid("O777777"), "groups": []string{"", group}})
	tok := "Bearer claims:" + string(claims)
	if _, _, _, err := a.Operator(context.Background(), tok, admin, group); err != nil {
		t.Fatalf("control: member of the operator group refused: %v", err)
	}
	if _, _, _, err := a.Operator(context.Background(), tok, admin, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("empty groupID: err = %v, want ErrForbidden", err)
	}
}
