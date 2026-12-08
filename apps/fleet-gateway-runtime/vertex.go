package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/navikt/copilot/fleet-gateway-runtime/internal/vertexproxy"
	"github.com/navikt/copilot/lib/actorjwt"
)

// Fixed for dev (#3369). Only the price and the app role come from the environment.
const (
	devCluster      = "dev-gcp"
	vertexSA        = "fleet-gateway-runtime@" + vertexproxy.DevProject + ".iam.gserviceaccount.com"
	fleetControlURL = "http://fleet-control"
	fleetControlAPI = "api://dev-gcp.copilot.fleet-control/.default"
	metadataToken   = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"
	iamCredentials  = "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/" + vertexSA + ":generateAccessToken"
	// Project-level setting; a project-wide resource on the global host, per the v1 discovery doc. Reading it moves no prompt data.
	cacheConfigURL = "https://aiplatform.googleapis.com/v1/projects/" + vertexproxy.DevProject + "/cacheConfig"
	// proxyWriteSlack covers the rest of a call: token checks and lookups (10 s client timeouts), the body read
	// (10 s), reservation and audit before the call; settle, audit and the reply after it.
	proxyWriteSlack = 2 * time.Minute
)

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// seams lets tests point the outbound calls at fakes.
type seams struct {
	client                                *http.Client
	issuerClient                          *http.Client // reaches the actor JWT issuer; nil is client
	gatewayTLS                            *tls.Config  // the MCP proxy's TLS to fleet-gateway; nil is the system pool
	fleetControl, metadata, iamCredential string
	cacheConfig                           string
}

func defaultSeams() seams {
	return seams{client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		fleetControl: fleetControlURL, metadata: metadataToken, iamCredential: iamCredentials, cacheConfig: cacheConfigURL}
}

// newVertexProxy builds the proxy for FLEET_VERTEX_PROXY=on. Dev cluster only; every missing setting refuses startup,
// and so does an actor JWT issuer whose discovery document or key set cannot be read.
func newVertexProxy(ctx context.Context, getenv func(string) string, s seams) (*vertexproxy.Handler, error) {
	if c := getenv("NAIS_CLUSTER_NAME"); c != devCluster {
		return nil, fmt.Errorf("%s=on is allowed in %s only", vertexproxy.EnvSwitch, devCluster)
	}
	// Missing or unparsable is 0, which vertexproxy.New refuses as a missing price.
	in, _ := strconv.ParseInt(getenv("FLEET_VERTEX_PRICE_INPUT_MICRO_USD"), 10, 64)
	out, _ := strconv.ParseInt(getenv("FLEET_VERTEX_PRICE_OUTPUT_MICRO_USD"), 10, 64)
	tokenURL := getenv("NAIS_TOKEN_ENDPOINT")
	if p, err := url.Parse(tokenURL); err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
		return nil, errors.New("NAIS_TOKEN_ENDPOINT must be an http(s) URL")
	}
	cfg := vertexproxy.Config{
		Enabled: true, Project: vertexproxy.DevProject,
		Price:  vertexproxy.Price{InputPerMTok: in, OutputPerMTok: out},
		Issuer: getenv("ACTOR_JWT_ISSUER"), Audience: getenv("ACTOR_JWT_AUDIENCE"),
		MaxBodyBytes: 1 << 20, MaxResponseBytes: 8 << 20, MaxOutputTokens: 32_768,
		CallDeadline: vertexproxy.MaxCallDeadline, RevalidateEvery: 5 * time.Second,
	}
	if cfg.Issuer == "" || cfg.Audience == "" {
		return nil, errors.New("ACTOR_JWT_ISSUER and ACTOR_JWT_AUDIENCE are required")
	}
	ic := s.issuerClient
	if ic == nil {
		ic = s.client
	}
	ver, err := actorjwt.New(ctx, cfg.Issuer, ic, nil)
	if err != nil {
		return nil, err
	}
	tokens := &saTokens{metadata: s.metadata, iam: s.iamCredential, client: s.client}
	if err := requireCacheDisabled(ctx, s.client, s.cacheConfig, tokens); err != nil {
		return nil, err
	}
	authz := &leaseAuthz{base: s.fleetControl, texas: tokenURL, client: s.client}
	return vertexproxy.New(cfg, vertexproxy.Deps{
		Verifier: ver,
		Authz:    authz,
		Budget:   &fleetBudget{authz: authz, retryWait: time.Second},
		Ledger:   vertexproxy.NewMemLedger(), // shortcut: team cap in memory, one replica; the job cap is in fleet-control (fleetBudget)
		Audit:    &stdoutAudit{w: os.Stdout},
		Tokens:   tokens,
	})
}

// requireCacheDisabled refuses startup unless the project's cacheConfig says disableCache: true (zero data retention).
func requireCacheDisabled(ctx context.Context, c *http.Client, u string, tokens vertexproxy.TokenSource) error {
	tok, err := tokens.Token(ctx)
	if err != nil {
		return fmt.Errorf("cacheConfig: token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("cacheConfig: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("cacheConfig: status %d", resp.StatusCode)
	}
	// A map, not a struct: struct decoding matches keys case-insensitively.
	var cc map[string]any
	if err := decodeLimited(resp.Body, &cc); err != nil {
		return fmt.Errorf("cacheConfig: %w", err)
	}
	if cc["disableCache"] != true {
		return fmt.Errorf("cacheConfig: implicit caching is not disabled in %s; zero data retention requires disableCache: true", vertexproxy.DevProject)
	}
	return nil
}

func postJSON(ctx context.Context, c *http.Client, u string, body any, header http.Header) (*http.Response, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	return c.Do(req)
}

// decodeLimited reads the whole answer, refuses more than 1 MiB, and refuses trailing data after the JSON value.
func decodeLimited(r io.Reader, v any) error {
	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return err
	}
	if len(b) > limit {
		return errors.New("answer too large")
	}
	return json.Unmarshal(b, v)
}

// leaseAuthz asks fleet-control for the job's active lease, with the runtime's own Entra app token.
type leaseAuthz struct {
	base, texas string
	client      *http.Client
	now         func() time.Time // test seam for the TTL arithmetic; nil is time.Now
	leases      vertexproxy.Leases
}

func (a *leaseAuthz) clock() time.Time {
	if a.now == nil {
		return time.Now()
	}
	return a.now()
}

// errNoLease is fleet-control's own verdict that the job has no lease a model call may use.
var errNoLease = fmt.Errorf("%w: no usable lease", vertexproxy.ErrNoAccess)

// jobKey is one key per attempt, so a lookup for a stale attempt (404) revokes only that attempt's calls and
// never the newer attempt's lease.
func jobKey(a vertexproxy.Actor) string { return a.Team + "\x00" + a.JobID + "\x00" + a.Attempt }

// effect is what one lookup answer does to the job's lease in Leases. See the table on lookup.
type effect int

const (
	noPublish effect = iota // outage: only the call that saw it fails
	setEnd                  // keep or shorten (or renew) the lease to the confirmed end
	endNow                  // the lease has ended for every call on it
)

// check runs one lookup and applies its effect; the caller holds the job's lookup lock, so no older answer
// for the job can land after a newer one.
func (a *leaseAuthz) check(ctx context.Context, act vertexproxy.Actor) (*vertexproxy.Lease, activeLease, error) {
	l, eff, err := a.lookup(ctx, act)
	switch eff {
	case endNow:
		a.leases.Revoke(jobKey(act))
	case setEnd:
		gen := a.leases.Publish(jobKey(act), l.LeaseID, l.Team, l.validUntil)
		if !a.clock().Before(l.validUntil) { // published anyway, so every call on this lease stops too
			return nil, activeLease{}, errors.New("lease lookup: answer arrived after the lease ended")
		}
		return gen, l, nil
	}
	return nil, activeLease{}, err
}

type activeLease struct {
	JobID      int64      `json:"job_id"`
	Team       string     `json:"team"`
	Attempt    int64      `json:"attempt"`
	LeaseID    string     `json:"lease_id"`
	Workload   nullableID `json:"workload_client_id"`
	TTLSeconds *int       `json:"lease_ttl_seconds"` // nil: missing, an outage; 0: the lease has ended
	Command    string     `json:"command"`
	validUntil time.Time
}

// nullableID is a client id that must be present: null is a person's job from my-copilot, a missing key is
// a malformed answer (an older fleet-control), never a person's job.
type nullableID struct {
	set bool
	v   *string
}

func (n *nullableID) UnmarshalJSON(b []byte) error {
	n.set = true
	if string(b) == "null" {
		return nil
	}
	return json.Unmarshal(b, &n.v)
}

func (n nullableID) String() string {
	if n.v == nil {
		return ""
	}
	return *n.v
}

func (a *leaseAuthz) m2mToken(ctx context.Context) (string, error) {
	return texasToken(ctx, a.client, a.texas, fleetControlAPI)
}

// texasToken gets the runtime's own Entra app token for one target. Each target has its own call, so a token
// for one app is never sent to another.
func texasToken(ctx context.Context, c *http.Client, texas, target string) (string, error) {
	resp, err := postJSON(ctx, c, texas, map[string]string{"identity_provider": "entra_id", "target": target}, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	var t struct {
		AccessToken string `json:"access_token"`
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("texas token: status %d", resp.StatusCode)
	}
	if err := decodeLimited(resp.Body, &t); err != nil {
		return "", fmt.Errorf("texas token: %w", err)
	}
	if t.AccessToken == "" {
		return "", errors.New("texas token: empty")
	}
	return t.AccessToken, nil
}

// lookup asks fleet-control for the job's lease and returns the answer's effect, per the answer table on
// vertexproxy.Leases (internal/vertexproxy/lease.go).
func (a *leaseAuthz) lookup(ctx context.Context, act vertexproxy.Actor) (activeLease, effect, error) {
	id, err := strconv.ParseInt(act.JobID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != act.JobID {
		return activeLease{}, noPublish, vertexproxy.ErrNoAccess
	}
	attempt, err := strconv.ParseInt(act.Attempt, 10, 64)
	if err != nil || attempt <= 0 || strconv.FormatInt(attempt, 10) != act.Attempt || act.Team == "" {
		return activeLease{}, noPublish, vertexproxy.ErrNoAccess
	}
	// TTL counts from before the request leaves, so a slow answer cannot stretch the lease.
	sent := a.clock()
	tok, err := a.m2mToken(ctx)
	if err != nil {
		return activeLease{}, noPublish, err
	}
	q := url.Values{"job_id": {act.JobID}, "team": {act.Team}, "attempt": {act.Attempt}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/internal/v1/runtime/leases?"+q.Encode(), nil)
	if err != nil {
		return activeLease{}, noPublish, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := a.client.Do(req)
	if err != nil {
		return activeLease{}, noPublish, err
	}
	defer func() { _ = resp.Body.Close() }()
	fromHandler := resp.Header.Get("Cache-Control") == "no-store"
	switch {
	case resp.StatusCode == http.StatusOK && fromHandler:
	case resp.StatusCode == http.StatusNotFound && fromHandler:
		return activeLease{}, endNow, errNoLease
	default:
		return activeLease{}, noPublish, fmt.Errorf("lease lookup: status %d", resp.StatusCode)
	}
	var l activeLease
	if err := decodeLimited(resp.Body, &l); err != nil {
		return activeLease{}, noPublish, fmt.Errorf("lease lookup: %w", err)
	}
	// The attempt and team must be the token's own: fleet-control compares them too, this is the second check.
	if l.JobID != id || l.Team != act.Team || l.Attempt != attempt || !l.Workload.set || (l.Workload.v != nil && !uuidRe.MatchString(*l.Workload.v)) || l.LeaseID == "" || l.TTLSeconds == nil || *l.TTLSeconds < 0 || *l.TTLSeconds > 3600 ||
		(l.Command != "continue" && l.Command != "cancel") {
		return activeLease{}, noPublish, errors.New("lease lookup: malformed answer")
	}
	if *l.TTLSeconds == 0 || l.Command == "cancel" { // cancel: the worker keeps its lease to stop, but starts no model call
		return activeLease{}, endNow, errNoLease
	}
	l.validUntil = sent.Add(time.Duration(*l.TTLSeconds) * time.Second)
	return l, setEnd, nil
}

func (a *leaseAuthz) Authorize(ctx context.Context, act vertexproxy.Actor, _ string) (vertexproxy.Grant, error) {
	unlock, err := a.leases.Lock(ctx, jobKey(act))
	if err != nil {
		return vertexproxy.Grant{}, err
	}
	defer unlock()
	gen, l, err := a.check(ctx, act)
	if err != nil {
		return vertexproxy.Grant{}, err
	}
	return vertexproxy.Grant{Team: l.Team, JobID: act.JobID, Attempt: act.Attempt, LeaseID: l.LeaseID, Workload: l.Workload.String(), Lease: gen}, nil
}

// Revalidate fails once the grant's lease generation has ended, and the lookup itself may not run past its end,
// so a slow or unreachable fleet-control cannot keep a call alive on an ended lease.
func (a *leaseAuthz) Revalidate(ctx context.Context, g vertexproxy.Grant) error {
	if g.Lease == nil {
		return vertexproxy.ErrNoAccess
	}
	act := vertexproxy.Actor{Team: g.Team, JobID: g.JobID, Attempt: g.Attempt}
	unlock, err := a.leases.Lock(ctx, jobKey(act))
	if err != nil {
		return err
	}
	defer unlock()
	until, _, live := g.Lease.State()
	if !live {
		return vertexproxy.ErrNoAccess
	}
	ctx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	if _, _, err := a.check(ctx, act); err != nil {
		return err
	}
	if _, _, live := g.Lease.State(); !live { // another lease ID or team replaced this generation
		return vertexproxy.ErrNoAccess
	}
	return nil
}

// saTokens takes the pod's own Google token from the metadata server and trades it for a short token
// for the Vertex service account (binding recorded in ~/handoff/nav-fleet/vertex-iam-dev.md, 7 Dec).
type saTokens struct {
	metadata, iam string
	client        *http.Client
	mu            sync.Mutex
	tok           string
	exp           time.Time
}

func (s *saTokens) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tok != "" && time.Until(s.exp) > time.Minute {
		return s.tok, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.metadata, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	var pod struct {
		AccessToken string `json:"access_token"`
	}
	err = decodeLimited(resp.Body, &pod)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || err != nil || pod.AccessToken == "" {
		return "", fmt.Errorf("metadata token: status %d", resp.StatusCode)
	}
	resp, err = postJSON(ctx, s.client, s.iam, map[string]any{"scope": []string{"https://www.googleapis.com/auth/cloud-platform"}, "lifetime": "900s"},
		http.Header{"Authorization": {"Bearer " + pod.AccessToken}})
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	var sa struct {
		AccessToken string    `json:"accessToken"`
		ExpireTime  time.Time `json:"expireTime"`
	}
	if resp.StatusCode != http.StatusOK || decodeLimited(resp.Body, &sa) != nil || sa.AccessToken == "" {
		return "", fmt.Errorf("generateAccessToken: status %d", resp.StatusCode)
	}
	// We asked for 900 s. Refuse a token that is nearly spent or lives longer than asked (1 min clock tolerance).
	if left := time.Until(sa.ExpireTime); left < 2*time.Minute || left > 16*time.Minute {
		return "", errors.New("generateAccessToken: lifetime out of range")
	}
	s.tok, s.exp = sa.AccessToken, sa.ExpireTime
	return s.tok, nil
}

// stdoutAudit writes the metadata-only record as one JSON line and returns the write error, so a failed
// admitted record stops the call. shortcut: log only, until the audit table exists (3.7).
type stdoutAudit struct {
	mu sync.Mutex
	w  io.Writer
}

func (a *stdoutAudit) Record(_ context.Context, r vertexproxy.AuditRecord) error {
	b, err := json.Marshal(struct {
		Msg   string                  `json:"msg"`
		Audit vertexproxy.AuditRecord `json:"audit"`
	}{"vertex call", r})
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	_, err = a.w.Write(append(b, '\n'))
	return err
}

// maxVertexInFlight bounds memory. Measured (TestPeakMemoryFourMaxCalls) with the earlier 4 MiB body cap: 4 calls at the body, response and part
// limits peaked at 187-213 MiB RSS accepted and 82-87 MiB refused, test harness included, under the 256 MiB limit. An OOM would also wipe the in-memory ledger.
const maxVertexInFlight = 4

// limitInFlight refuses a call at once with 503 when all slots are taken, before the body is read.
func limitInFlight(h http.Handler, n int) http.Handler {
	slots := make(chan struct{}, n)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			h.ServeHTTP(w, r)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"error":"unavailable"}`)
		}
	})
}

// fleetBudget is the job's ledger in fleet-control (POST /internal/v1/runtime/leases/{jobId}/budget, #3573),
// called with the runtime's own Entra token over the same private route as the lease lookup.
type fleetBudget struct {
	authz     *leaseAuthz // for the base URL, Texas and the HTTP client
	retryWait time.Duration
}

var errBudgetRefused = errors.New("job budget: refused")

// call sends one operation. done is false only when a retry could still succeed (no answer, 5xx).
func (b *fleetBudget) call(ctx context.Context, jobID string, body map[string]any) (done bool, err error) {
	tok, err := b.authz.m2mToken(ctx)
	if err != nil {
		return false, err
	}
	resp, err := postJSON(ctx, b.authz.client, b.authz.base+"/internal/v1/runtime/leases/"+url.PathEscape(jobID)+"/budget", body,
		http.Header{"Authorization": {"Bearer " + tok}})
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusOK:
		return true, nil
	case resp.StatusCode == http.StatusForbidden:
		var e struct {
			Code string `json:"code"`
		}
		if decodeLimited(resp.Body, &e) == nil && e.Code == "budget_exceeded" {
			return true, vertexproxy.ErrCapExceeded
		}
		return true, errBudgetRefused
	case resp.StatusCode >= 500:
		return false, fmt.Errorf("job budget: status %d", resp.StatusCode)
	}
	return true, fmt.Errorf("%w: status %d", errBudgetRefused, resp.StatusCode)
}

// Reserve is tried once: anything but a 200 means no call.
func (b *fleetBudget) Reserve(ctx context.Context, jobID, leaseID, reservationID string, amount int64) error {
	_, err := b.call(ctx, jobID, map[string]any{"op": "reserve", "lease_id": leaseID, "reservation_id": reservationID, "amount_micro_usd": amount})
	return err
}

// closeOp retries with the same reservation ID, which fleet-control counts once. If every try fails, the
// fleet-control sweeper settles the reservation at the full hold after the lease ends.
func (b *fleetBudget) closeOp(ctx context.Context, jobID string, body map[string]any) error {
	var err error
	for try := range 3 {
		if try > 0 {
			select {
			case <-time.After(b.retryWait):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		var done bool
		if done, err = b.call(ctx, jobID, body); done {
			return err
		}
	}
	return err
}

func (b *fleetBudget) Settle(ctx context.Context, jobID, reservationID string, actual int64) error {
	return b.closeOp(ctx, jobID, map[string]any{"op": "settle", "reservation_id": reservationID, "amount_micro_usd": actual})
}

func (b *fleetBudget) Release(ctx context.Context, jobID, reservationID string) error {
	return b.closeOp(ctx, jobID, map[string]any{"op": "release", "reservation_id": reservationID, "amount_micro_usd": 0})
}
