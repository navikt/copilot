package auth

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testGHAud      = "https://fleet-deploy.ekstern.dev.nav.no"
	testGHWorkflow = "navikt/fleet-ci/.github/workflows/apply.yml@refs/tags/v1"
	testGHOrg      = 11848947
	testGHSHA      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

var testGHKey = func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}()

// ghJWKS serves pub as kid "k1"; fetches counts requests; down makes it answer 500.
type ghJWKS struct {
	*httptest.Server
	fetches atomic.Int32
	down    atomic.Bool
	// keys replaces the served key list when set; hold, when set, blocks each fetch until closed.
	keys atomic.Pointer[[]map[string]string]
	hold chan struct{}
}

func ghJWK(kid string, pub *rsa.PublicKey) map[string]string {
	return map[string]string{"kty": "RSA", "kid": kid, "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())}
}

func newTestJWKS(t *testing.T) *ghJWKS {
	t.Helper()
	j := &ghJWKS{}
	j.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		j.fetches.Add(1)
		if j.hold != nil {
			<-j.hold
		}
		if k := j.keys.Load(); k != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": *k})
			return
		}
		if j.down.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(testGHKey.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(testGHKey.E)).Bytes()),
		}}})
	}))
	t.Cleanup(j.Close)
	return j
}

func ghClaims(now time.Time) map[string]any {
	return map[string]any{
		"iss": GitHubIssuer, "aud": testGHAud, "iat": now.Unix(), "nbf": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"jti": "jti-1", "repository_id": "123", "repository_owner_id": "11848947", "repository": "navikt/x",
		"ref": "refs/heads/main", "ref_type": "branch", "sha": "0123456789abcdef0123456789abcdef01234567",
		"event_name": "push", "job_workflow_ref": testGHWorkflow, "job_workflow_sha": testGHSHA,
		"runner_environment": "github-hosted",
		"ref_protected":      "true", "actor_id": "4242",
	}
}

func ghSign(hdr, claims map[string]any) string {
	h, _ := json.Marshal(hdr)
	c, _ := json.Marshal(claims)
	in := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(c)
	var sig []byte
	switch hdr["alg"] {
	case "RS256", "RS512":
		// RS512 is an RS256 signature under another label: only the alg check refuses it.
		d := sha256.Sum256([]byte(in))
		sig, _ = rsa.SignPKCS1v15(rand.Reader, testGHKey, crypto.SHA256, d[:])
	case "HS256":
		// Alg confusion: HMAC keyed with the public modulus.
		m := hmac.New(sha256.New, testGHKey.N.Bytes())
		m.Write([]byte(in))
		sig = m.Sum(nil)
	}
	return in + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func ghToken(claims map[string]any) string {
	return ghSign(map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"}, claims)
}

func testVerifier(t *testing.T, j *ghJWKS, now time.Time) *GitHubVerifier {
	t.Helper()
	v, err := NewGitHubVerifier(j.URL, testGHAud, testGHWorkflow, testGHSHA, testGHOrg)
	if err != nil {
		t.Fatal(err)
	}
	v.now = func() time.Time { return now }
	return v
}

func TestGitHubVerifyAccepts(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	v := testVerifier(t, newTestJWKS(t), now)
	for _, mut := range []func(map[string]any){
		func(map[string]any) {},
		func(c map[string]any) { c["event_name"] = "workflow_dispatch" },
		func(c map[string]any) {
			c["event_name"], c["ref"], c["ref_type"] = "pull_request", "refs/pull/42/merge", ""
		},
		func(c map[string]any) {
			c["exp"] = now.Add(-59 * time.Second).Unix()
			c["iat"] = now.Add(-5 * time.Minute).Unix()
		},
		func(c map[string]any) { c["nbf"] = now.Add(59 * time.Second).Unix() },
		func(c map[string]any) { c["exp"] = c["iat"].(int64) + 600 },
	} {
		c := ghClaims(now)
		mut(c)
		got, err := v.Verify(context.Background(), ghToken(c))
		if err != nil {
			t.Fatalf("claims %v: %v", c, err)
		}
		if got.RepositoryID != 123 || got.RepositoryOwnerID != testGHOrg || got.JTI != "jti-1" || got.ActorID != 4242 || !got.RefProtected {
			t.Errorf("claims = %+v", got)
		}
	}
	c := ghClaims(now)
	c["ref_protected"] = "false"
	if got, err := v.Verify(context.Background(), ghToken(c)); err != nil || got.RefProtected {
		t.Errorf("ref_protected false: %+v, %v", got, err)
	}
}

// One case per guard: each fails if that guard is removed.
func TestGitHubVerifyRefuses(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	v := testVerifier(t, newTestJWKS(t), now)
	rs := map[string]any{"alg": "RS256", "kid": "k1"}
	cases := map[string]struct {
		hdr  map[string]any
		mut  func(map[string]any)
		want error
	}{
		"alg none":           {map[string]any{"alg": "none", "kid": "k1"}, nil, ErrUnauthorized},
		"alg HS256":          {map[string]any{"alg": "HS256", "kid": "k1"}, nil, ErrUnauthorized},
		"alg RS512 label":    {map[string]any{"alg": "RS512", "kid": "k1"}, nil, ErrUnauthorized},
		"crit":               {map[string]any{"alg": "RS256", "kid": "k1", "crit": []string{"x"}}, nil, ErrUnauthorized},
		"iss":                {rs, func(c map[string]any) { c["iss"] = GitHubIssuer + "/" }, ErrUnauthorized},
		"aud array":          {rs, func(c map[string]any) { c["aud"] = []string{testGHAud, "https://fleet-deploy.nav.no"} }, ErrUnauthorized},
		"workflow other sha": {rs, func(c map[string]any) { c["job_workflow_sha"] = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" }, ErrWorkflowNotAllowed},
		"aud other env":      {rs, func(c map[string]any) { c["aud"] = "https://fleet-deploy.nav.no" }, ErrUnauthorized},
		"expired past skew": {rs, func(c map[string]any) {
			c["exp"] = now.Add(-61 * time.Second).Unix()
			c["iat"] = now.Add(-5 * time.Minute).Unix()
		}, ErrUnauthorized},
		"nbf past skew":      {rs, func(c map[string]any) { c["nbf"] = now.Add(61 * time.Second).Unix() }, ErrUnauthorized},
		"iat in future":      {rs, func(c map[string]any) { c["iat"] = now.Add(2 * time.Minute).Unix() }, ErrUnauthorized},
		"lifetime over 600":  {rs, func(c map[string]any) { c["exp"] = c["iat"].(int64) + 601 }, ErrUnauthorized},
		"no nbf":             {rs, func(c map[string]any) { delete(c, "nbf") }, ErrUnauthorized},
		"other org":          {rs, func(c map[string]any) { c["repository_owner_id"] = "1" }, ErrUnauthorized},
		"owner id not a num": {rs, func(c map[string]any) { c["repository_owner_id"] = "navikt" }, ErrUnauthorized},
		"no jti":             {rs, func(c map[string]any) { delete(c, "jti") }, ErrUnauthorized},
		"bad sha":            {rs, func(c map[string]any) { c["sha"] = "main" }, ErrUnauthorized},
		"bad repo id":        {rs, func(c map[string]any) { c["repository_id"] = "0" }, ErrUnauthorized},
		"no iat":             {rs, func(c map[string]any) { delete(c, "iat") }, ErrUnauthorized},
		"no ref_protected":   {rs, func(c map[string]any) { delete(c, "ref_protected") }, ErrUnauthorized},
		"ref_protected bool": {rs, func(c map[string]any) { c["ref_protected"] = true }, ErrUnauthorized},
		"no actor_id":        {rs, func(c map[string]any) { delete(c, "actor_id") }, ErrUnauthorized},
		"actor_id zero":      {rs, func(c map[string]any) { c["actor_id"] = "0" }, ErrUnauthorized},
		"pull_request_target": {rs, func(c map[string]any) {
			c["event_name"], c["ref"] = "pull_request_target", "refs/pull/42/merge"
		}, ErrGitHubForbidden},
		"workflow_run":           {rs, func(c map[string]any) { c["event_name"] = "workflow_run" }, ErrGitHubForbidden},
		"push to tag":            {rs, func(c map[string]any) { c["ref"], c["ref_type"] = "refs/tags/v1", "tag" }, ErrGitHubForbidden},
		"push tag ref as branch": {rs, func(c map[string]any) { c["ref"] = "refs/tags/x" }, ErrGitHubForbidden},
		"push pull ref":          {rs, func(c map[string]any) { c["ref"] = "refs/pull/1/merge" }, ErrGitHubForbidden},
		"dispatch tag ref": {rs, func(c map[string]any) {
			c["event_name"], c["ref"] = "workflow_dispatch", "refs/tags/x"
		}, ErrGitHubForbidden},
		"pr head ref":        {rs, func(c map[string]any) { c["event_name"], c["ref"] = "pull_request", "refs/pull/42/head" }, ErrGitHubForbidden},
		"other workflow":     {rs, func(c map[string]any) { c["job_workflow_ref"] = "navikt/x/.github/workflows/apply.yml@refs/heads/main" }, ErrWorkflowNotAllowed},
		"self-hosted runner": {rs, func(c map[string]any) { c["runner_environment"] = "self-hosted" }, ErrGitHubForbidden},
		"no runner claim":    {rs, func(c map[string]any) { delete(c, "runner_environment") }, ErrGitHubForbidden},
		"workflow other ref": {rs, func(c map[string]any) {
			c["job_workflow_ref"] = "navikt/fleet-ci/.github/workflows/apply.yml@refs/tags/v2"
		}, ErrWorkflowNotAllowed},
	}
	for name, tc := range cases {
		c := ghClaims(now)
		if tc.mut != nil {
			tc.mut(c)
		}
		if _, err := v.Verify(context.Background(), ghSign(tc.hdr, c)); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
	tok := ghToken(ghClaims(now))
	if _, err := v.Verify(context.Background(), tok[:len(tok)-4]+"AAAA"); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("bad signature: err = %v", err)
	}
}

// Unknown kids fetch the JWKS at most once a minute; a known kid never refetches within the TTL.
func TestGitHubJWKSRefetchLimit(t *testing.T) {
	j := newTestJWKS(t)
	now := time.Unix(1_800_000_000, 0)
	v := testVerifier(t, j, now)
	bad := ghSign(map[string]any{"alg": "RS256", "kid": "nope"}, ghClaims(now))
	for range 20 {
		_, _ = v.Verify(context.Background(), bad)
		_, _ = v.Verify(context.Background(), ghToken(ghClaims(now)))
	}
	if n := j.fetches.Load(); n != 1 {
		t.Fatalf("fetches = %d in one minute, want 1", n)
	}
	v.now = func() time.Time { return now.Add(61 * time.Second) }
	_, _ = v.Verify(context.Background(), bad)
	if n := j.fetches.Load(); n != 2 {
		t.Errorf("fetches = %d after a minute, want 2", n)
	}
}

// No valid cache and GitHub down: 503, never 401 and never a pass. An expired cache is not valid.
func TestGitHubJWKSUnavailable(t *testing.T) {
	j := newTestJWKS(t)
	now := time.Unix(1_800_000_000, 0)
	j.down.Store(true)
	v := testVerifier(t, j, now)
	if _, err := v.Verify(context.Background(), ghToken(ghClaims(now))); !errors.Is(err, ErrJWKSUnavailable) {
		t.Fatalf("down without cache: err = %v", err)
	}
	j.down.Store(false)
	v.now = func() time.Time { return now.Add(2 * time.Minute) }
	if _, err := v.Verify(context.Background(), ghToken(ghClaims(now.Add(2*time.Minute)))); err != nil {
		t.Fatalf("after recovery: %v", err)
	}
	j.down.Store(true)
	later := now.Add(2*time.Minute + jwksTTL)
	v.now = func() time.Time { return later }
	if _, err := v.Verify(context.Background(), ghToken(ghClaims(later))); !errors.Is(err, ErrJWKSUnavailable) {
		t.Errorf("down with expired cache: err = %v", err)
	}
}

func TestNewGitHubVerifierNeedsConfig(t *testing.T) {
	for _, tc := range []struct {
		aud, wf, sha string
		org          int64
	}{
		{"", testGHWorkflow, testGHSHA, testGHOrg},
		{testGHAud, "", testGHSHA, testGHOrg},
		{testGHAud, testGHWorkflow, testGHSHA, 0},
		{testGHAud, testGHWorkflow, "", testGHOrg},
		{testGHAud, testGHWorkflow, "main", testGHOrg},
		{testGHAud, testGHWorkflow, testGHSHA + ",main", testGHOrg},
		{testGHAud, testGHWorkflow, testGHSHA + ",", testGHOrg},
		{testGHAud, testGHWorkflow, testGHSHA + "@2027-13-01", testGHOrg},
		{testGHAud, testGHWorkflow, testGHSHA + "@0000-12-31", testGHOrg},
		{testGHAud, testGHWorkflow, testGHSHA + "," + testGHSHA, testGHOrg},
		{testGHAud, "navikt/fleet-ci/.github/workflows/apply.yml@refs/heads/main", testGHSHA, testGHOrg},
		{testGHAud, "navikt/fleet-ci/.github/workflows/apply.yml", testGHSHA, testGHOrg},
	} {
		if _, err := NewGitHubVerifier(GitHubJWKSURL, tc.aud, tc.wf, tc.sha, tc.org); err == nil {
			t.Errorf("accepted %+v", tc)
		}
	}
}

// A warm cache keeps serving its keys, but a kid it lacks is 503 when the refresh failed or is cooling down:
// the key may be new, so the verifier cannot call the token invalid.
func TestGitHubUnknownKidWithoutFreshJWKS(t *testing.T) {
	j := newTestJWKS(t)
	now := time.Unix(1_800_000_000, 0)
	v := testVerifier(t, j, now)
	newKid := func() string { return ghSign(map[string]any{"alg": "RS256", "kid": "k2"}, ghClaims(now)) }
	if _, err := v.Verify(context.Background(), newKid()); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("unknown kid after a fresh fetch: %v, want 401", err)
	}
	if _, err := v.Verify(context.Background(), newKid()); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("unknown kid in the cooldown after a good fetch: %v, want 401", err)
	}
	j.down.Store(true)
	now = now.Add(2 * time.Minute)
	v.now = func() time.Time { return now }
	if _, err := v.Verify(context.Background(), newKid()); !errors.Is(err, ErrJWKSUnavailable) {
		t.Errorf("unknown kid after a failed refresh: %v, want 503", err)
	}
	if _, err := v.Verify(context.Background(), newKid()); !errors.Is(err, ErrJWKSUnavailable) {
		t.Errorf("unknown kid in the cooldown after a failed fetch: %v, want 503", err)
	}
	if _, err := v.Verify(context.Background(), ghToken(ghClaims(now))); err != nil {
		t.Errorf("cached key after a failed refresh: %v", err)
	}
}

// A caller that gives up during the refresh does not burn the once-a-minute fetch.
func TestGitHubJWKSRefreshSurvivesCancel(t *testing.T) {
	j := newTestJWKS(t)
	j.hold = make(chan struct{})
	now := time.Unix(1_800_000_000, 0)
	v := testVerifier(t, j, now)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _, _ = v.Verify(ctx, ghToken(ghClaims(now))); close(done) }()
	deadline := time.After(5 * time.Second)
	for j.fetches.Load() == 0 {
		select {
		case <-done:
			t.Fatal("verify returned before the JWKS fetch started")
		case <-deadline:
			t.Fatal("JWKS fetch never started")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	time.Sleep(20 * time.Millisecond)
	close(j.hold)
	<-done
	if _, err := v.Verify(context.Background(), ghToken(ghClaims(now))); err != nil || j.fetches.Load() != 1 {
		t.Errorf("after a cancelled caller: err %v, fetches %d; want the fetched key, 1 fetch", err, j.fetches.Load())
	}
}

// Weak, duplicate or non-signing keys are never used: with nothing else, the JWKS is unavailable.
func TestGitHubJWKSParserHardening(t *testing.T) {
	small, err := rsa.GenerateKey(rand.Reader, 1024) //nolint:gosec // the weak key the parser must refuse
	if err != nil {
		t.Fatal(err)
	}
	with := func(k map[string]string, key, val string) map[string]string {
		m := maps.Clone(k)
		m[key] = val
		return m
	}
	good := ghJWK("k1", &testGHKey.PublicKey)
	for name, keys := range map[string][]map[string]string{
		"under 2048 bits": {ghJWK("k1", &small.PublicKey)},
		"duplicate kid":   {good, good},
		"use enc":         {with(good, "use", "enc")},
		"alg RS512":       {with(good, "alg", "RS512")},
		"kty EC":          {with(good, "kty", "EC")},
	} {
		j := newTestJWKS(t)
		j.keys.Store(&keys)
		now := time.Unix(1_800_000_000, 0)
		if _, err := testVerifier(t, j, now).Verify(context.Background(), ghToken(ghClaims(now))); !errors.Is(err, ErrJWKSUnavailable) {
			t.Errorf("%s: err = %v, want ErrJWKSUnavailable", name, err)
		}
	}
}

// Every commit the release tag has pointed to is accepted; others are not.
func TestGitHubWorkflowSHAAllowList(t *testing.T) {
	j := newTestJWKS(t)
	now := time.Unix(1_800_000_000, 0)
	old := "cccccccccccccccccccccccccccccccccccccccc"
	v, err := NewGitHubVerifier(j.URL, testGHAud, testGHWorkflow, old+", "+testGHSHA, testGHOrg)
	if err != nil {
		t.Fatal(err)
	}
	v.now = func() time.Time { return now }
	for sha, want := range map[string]error{testGHSHA: nil, old: nil, "dddddddddddddddddddddddddddddddddddddddd": ErrWorkflowNotAllowed} {
		c := ghClaims(now)
		c["job_workflow_sha"] = sha
		if _, err := v.Verify(context.Background(), ghToken(c)); !errors.Is(err, want) {
			t.Errorf("sha %s: %v, want %v", sha[:4], err, want)
		}
	}
}

// A superseded commit stops being accepted after its expiry day (UTC), whether or not a new release follows.
func TestGitHubWorkflowSHAExpiry(t *testing.T) {
	j := newTestJWKS(t)
	day := time.Date(2027, 1, 7, 0, 0, 0, 0, time.UTC)
	old := "cccccccccccccccccccccccccccccccccccccccc"
	v, err := NewGitHubVerifier(j.URL, testGHAud, testGHWorkflow, old+"@2027-01-07,"+testGHSHA, testGHOrg)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		at   time.Time
		sha  string
		want error
	}{
		{day.Add(23 * time.Hour), old, nil},
		{day.Add(24 * time.Hour), old, ErrWorkflowNotAllowed},
		{day.AddDate(1, 0, 0), testGHSHA, nil},
	} {
		v.now = func() time.Time { return tc.at }
		c := ghClaims(tc.at)
		c["job_workflow_sha"] = tc.sha
		c["jti"] = tc.at.String() + tc.sha
		if _, err := v.Verify(context.Background(), ghToken(c)); !errors.Is(err, tc.want) {
			t.Errorf("%s at %s: %v, want %v", tc.sha[:4], tc.at, err, tc.want)
		}
	}
}

// M6: a slow refresh holds no lock. A cached kid answers at once, and a second caller for the missing kid
// waits for the same fetch and gets the new key, instead of a 401 from the cooldown.
func TestGitHubJWKSFetchHoldsNoLock(t *testing.T) {
	j := newTestJWKS(t)
	j.hold = make(chan struct{})
	release := sync.OnceFunc(func() { close(j.hold) })
	t.Cleanup(release)
	j.keys.Store(&[]map[string]string{ghJWK("k1", &testGHKey.PublicKey), ghJWK("k2", &testGHKey.PublicKey)})
	now := time.Unix(1_800_000_000, 0)
	v := testVerifier(t, j, now)
	v.keys, v.fetched, v.lastTry, v.lastOK = map[string]*rsa.PublicKey{"k1": &testGHKey.PublicKey}, now, now, true
	now = now.Add(2 * time.Minute)
	v.now = func() time.Time { return now }
	k2 := ghSign(map[string]any{"alg": "RS256", "kid": "k2"}, ghClaims(now))
	errs := make(chan error, 2)
	go func() { _, err := v.Verify(context.Background(), k2); errs <- err }()
	deadline := time.After(5 * time.Second)
	for j.fetches.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("JWKS fetch never started")
		case <-time.After(time.Millisecond):
		}
	}
	go func() { _, err := v.Verify(context.Background(), k2); errs <- err }()
	hit := make(chan error, 1)
	go func() { _, err := v.Verify(context.Background(), ghToken(ghClaims(now))); hit <- err }()
	select {
	case err := <-hit:
		if err != nil {
			t.Errorf("cached kid during a refresh: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Error("cached kid waited for the JWKS fetch")
	}
	select {
	case err := <-errs:
		t.Fatalf("a caller for the missing kid returned before the fetch ended: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	release()
	for range 2 {
		if err := <-errs; err != nil {
			t.Errorf("missing kid after the refresh: %v, want the new key", err)
		}
	}
	if n := j.fetches.Load(); n != 1 {
		t.Errorf("fetches = %d, want 1", n)
	}
}
