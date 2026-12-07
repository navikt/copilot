package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/navikt/copilot/fleet-gateway-runtime/internal/vertexproxy"
)

// Fixed for dev (#3369). Only the price and the app role come from the environment.
const (
	devCluster      = "dev-gcp"
	vertexSA        = "fleet-gateway-runtime@" + vertexproxy.DevProject + ".iam.gserviceaccount.com"
	fleetControlURL = "http://fleet-control"
	fleetControlAPI = "api://dev-gcp.copilot.fleet-control/.default"
	metadataToken   = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"
	iamCredentials  = "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/" + vertexSA + ":generateAccessToken"
	// proxyWriteSlack covers what the handler does after the call deadline: settle, audit and reply.
	proxyWriteSlack = 30 * time.Second
)

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// seams lets tests point the outbound calls at fakes.
type seams struct {
	client                                *http.Client
	fleetControl, metadata, iamCredential string
}

func defaultSeams() seams {
	return seams{client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		fleetControl: fleetControlURL, metadata: metadataToken, iamCredential: iamCredentials}
}

// newVertexProxy builds the proxy for FLEET_VERTEX_PROXY=on. Dev cluster only; every missing setting refuses startup.
func newVertexProxy(getenv func(string) string, s seams) (*vertexproxy.Handler, error) {
	if c := getenv("NAIS_CLUSTER_NAME"); c != devCluster {
		return nil, fmt.Errorf("%s=on is allowed in %s only", vertexproxy.EnvSwitch, devCluster)
	}
	in, err1 := strconv.ParseInt(getenv("FLEET_VERTEX_PRICE_INPUT_MICRO_USD"), 10, 64)
	out, err2 := strconv.ParseInt(getenv("FLEET_VERTEX_PRICE_OUTPUT_MICRO_USD"), 10, 64)
	if err1 != nil || err2 != nil {
		return nil, errors.New("FLEET_VERTEX_PRICE_INPUT_MICRO_USD and FLEET_VERTEX_PRICE_OUTPUT_MICRO_USD must be set (micro-USD per million tokens)")
	}
	introspect, tokenURL := getenv("NAIS_TOKEN_INTROSPECTION_ENDPOINT"), getenv("NAIS_TOKEN_ENDPOINT")
	for _, u := range []string{introspect, tokenURL} {
		if p, err := url.Parse(u); err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
			return nil, errors.New("NAIS_TOKEN_INTROSPECTION_ENDPOINT and NAIS_TOKEN_ENDPOINT must be http(s) URLs")
		}
	}
	cfg := vertexproxy.Config{
		Enabled: true, Project: vertexproxy.DevProject,
		Price:  vertexproxy.Price{InputPerMTok: in, OutputPerMTok: out},
		Issuer: getenv("AZURE_OPENID_CONFIG_ISSUER"), Audience: getenv("AZURE_APP_CLIENT_ID"), Role: getenv("FLEET_VERTEX_ROLE"),
		MaxBodyBytes: 4 << 20, MaxResponseBytes: 8 << 20, MaxOutputTokens: 32_768,
		CallDeadline: vertexproxy.MaxCallDeadline, RevalidateEvery: 5 * time.Second,
	}
	return vertexproxy.New(cfg, vertexproxy.Deps{
		Verifier: &texasVerifier{url: introspect, client: s.client},
		Authz:    &leaseAuthz{base: s.fleetControl, texas: tokenURL, client: s.client},
		Ledger:   vertexproxy.NewMemLedger(), // shortcut: one replica, memory only; the shared Postgres ledger comes before more replicas
		Audit:    slogAudit{},
		Tokens:   &saTokens{metadata: s.metadata, iam: s.iamCredential, client: s.client},
	})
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

func decodeLimited(r io.Reader, v any) error { return json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(v) }

// texasVerifier asks Texas to validate the caller's Entra token. Texas checks the signature; the proxy checks the claims.
type texasVerifier struct {
	url    string
	client *http.Client
}

type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*a = []string{one}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(a))
}

func (v *texasVerifier) Verify(ctx context.Context, bearer string) (vertexproxy.Claims, error) {
	resp, err := postJSON(ctx, v.client, v.url, map[string]string{"identity_provider": "azure", "token": bearer}, nil)
	if err != nil {
		return vertexproxy.Claims{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return vertexproxy.Claims{}, fmt.Errorf("texas introspection: status %d", resp.StatusCode)
	}
	var c struct {
		Active bool     `json:"active"`
		Iss    string   `json:"iss"`
		Aud    audience `json:"aud"`
		Azp    string   `json:"azp"`
		Idtyp  string   `json:"idtyp"`
		Roles  []string `json:"roles"`
		Nbf    int64    `json:"nbf"`
		Exp    int64    `json:"exp"`
	}
	if err := decodeLimited(resp.Body, &c); err != nil {
		return vertexproxy.Claims{}, fmt.Errorf("texas introspection: %w", err)
	}
	if !c.Active || c.Exp == 0 {
		return vertexproxy.Claims{}, vertexproxy.ErrInvalidToken
	}
	cl := vertexproxy.Claims{Issuer: c.Iss, Audience: c.Aud, AuthorizedParty: c.Azp, IDType: c.Idtyp, Roles: c.Roles, Expires: time.Unix(c.Exp, 0)}
	if c.Nbf != 0 {
		cl.NotBefore = time.Unix(c.Nbf, 0)
	}
	return cl, nil
}

// leaseAuthz asks fleet-control for the job's active lease, with the runtime's own Entra app token.
type leaseAuthz struct {
	base, texas string
	client      *http.Client
}

type activeLease struct {
	JobID   int64  `json:"job_id"`
	Team    string `json:"team"`
	LeaseID string `json:"lease_id"`
}

func (a *leaseAuthz) m2mToken(ctx context.Context) (string, error) {
	resp, err := postJSON(ctx, a.client, a.texas, map[string]string{"identity_provider": "azure", "target": fleetControlAPI}, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	var t struct {
		AccessToken string `json:"access_token"`
	}
	if resp.StatusCode != http.StatusOK || decodeLimited(resp.Body, &t) != nil || t.AccessToken == "" {
		return "", fmt.Errorf("texas token: status %d", resp.StatusCode)
	}
	return t.AccessToken, nil
}

func (a *leaseAuthz) lookup(ctx context.Context, azp, jobID string) (activeLease, error) {
	if !uuidRe.MatchString(azp) {
		return activeLease{}, vertexproxy.ErrUnknownProfile
	}
	id, err := strconv.ParseInt(jobID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != jobID {
		return activeLease{}, vertexproxy.ErrNoAccess
	}
	tok, err := a.m2mToken(ctx)
	if err != nil {
		return activeLease{}, err
	}
	q := url.Values{"job_id": {jobID}, "client_id": {azp}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+"/internal/v1/runtime/leases?"+q.Encode(), nil)
	if err != nil {
		return activeLease{}, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := a.client.Do(req)
	if err != nil {
		return activeLease{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized: // fleet-control: not a published agent profile
		return activeLease{}, vertexproxy.ErrUnknownProfile
	case http.StatusNotFound: // no live lease in the profile's scope
		return activeLease{}, vertexproxy.ErrNoAccess
	default:
		return activeLease{}, fmt.Errorf("lease lookup: status %d", resp.StatusCode)
	}
	var l activeLease
	if err := decodeLimited(resp.Body, &l); err != nil || l.JobID != id || l.Team == "" || l.LeaseID == "" {
		return activeLease{}, errors.New("lease lookup: malformed answer")
	}
	return l, nil
}

func sameLease(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (a *leaseAuthz) Authorize(ctx context.Context, azp, jobID, leaseID, _ string) (vertexproxy.Grant, error) {
	l, err := a.lookup(ctx, azp, jobID)
	if err != nil {
		return vertexproxy.Grant{}, err
	}
	if leaseID == "" || !sameLease(l.LeaseID, leaseID) {
		return vertexproxy.Grant{}, vertexproxy.ErrNoAccess
	}
	return vertexproxy.Grant{Team: l.Team, JobID: jobID, LeaseID: l.LeaseID, Profile: azp}, nil
}

func (a *leaseAuthz) Revalidate(ctx context.Context, g vertexproxy.Grant) error {
	l, err := a.lookup(ctx, g.Profile, g.JobID)
	if err != nil {
		return err
	}
	if !sameLease(l.LeaseID, g.LeaseID) || l.Team != g.Team {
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
	if resp.StatusCode != http.StatusOK || decodeLimited(resp.Body, &sa) != nil || sa.AccessToken == "" || sa.ExpireTime.IsZero() {
		return "", fmt.Errorf("generateAccessToken: status %d", resp.StatusCode)
	}
	s.tok, s.exp = sa.AccessToken, sa.ExpireTime
	return s.tok, nil
}

// slogAudit writes the metadata-only record as one JSON log line. shortcut: log only, until the audit table exists (3.7).
type slogAudit struct{}

func (slogAudit) Record(_ context.Context, r vertexproxy.AuditRecord) error {
	slog.Info("vertex call", "audit", r)
	return nil
}
