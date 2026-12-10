package auth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GitHub OIDC for fleet-ci (#3598, contract §2 checks 3-5 and 7). The core re-verifies the token the adapter
// forwards: it trusts nothing the adapter says about it.
const (
	GitHubIssuer  = "https://token.actions.githubusercontent.com"
	GitHubJWKSURL = GitHubIssuer + "/.well-known/jwks"
	// GitHubSkew is the clock skew allowed on exp, nbf and iat.
	GitHubSkew     = 60 * time.Second
	githubMaxLife  = 600 * time.Second
	jwksTTL        = time.Hour
	jwksRefetchGap = time.Minute
	githubTimeout  = 5 * time.Second
)

var (
	// ErrGitHubForbidden is a genuine GitHub token from an event, ref or workflow the core does not accept (403).
	ErrGitHubForbidden = errors.New("github token not allowed here")
	// ErrWorkflowNotAllowed is a genuine GitHub token from another workflow, or a commit of it not on the allow-list (403).
	ErrWorkflowNotAllowed = errors.New("github workflow not allowed")
	// ErrJWKSUnavailable means no valid JWKS cache and the fetch failed (503).
	ErrJWKSUnavailable = errors.New("github jwks unavailable")

	pullMergeRef = regexp.MustCompile(`^refs/pull/[1-9][0-9]*/merge$`)
	sha40        = regexp.MustCompile(`^[0-9a-f]{40}$`)
	workflowRef  = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/\.github/workflows/[A-Za-z0-9_.-]+\.ya?ml@(refs/tags/[A-Za-z0-9_./-]+|[0-9a-f]{40})$`)
)

// GitHubClaims are the verified claims of a GitHub Actions OIDC token. Only Verify builds one.
type GitHubClaims struct {
	JTI               string
	RepositoryID      int64
	RepositoryOwnerID int64
	Repository        string
	Ref               string
	RefType           string
	SHA               string
	EventName         string
	JobWorkflowRef    string
	JobWorkflowSHA    string
	RunID             string
	RunAttempt        string
	// RefProtected is GitHub's ref_protected: a protection rule exists on Ref, not that review is required.
	RefProtected bool
	// ActorID is GitHub's numeric actor_id; the name is never kept.
	ActorID  int64
	IssuedAt time.Time
	Expiry   time.Time
}

// GitHubVerifier checks GitHub Actions OIDC tokens against a cached JWKS.
type GitHubVerifier struct {
	jwksURL     string
	audience    string
	workflowRef string
	// workflowSHAs maps every commit the release tag has pointed to (FLEET_CI_WORKFLOW_SHAS) to the end of the
	// day it stops being accepted; zero means no end. Superseded commits expire even if no release follows.
	workflowSHAs map[string]time.Time
	orgID        int64
	client       *http.Client
	now          func() time.Time

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	fetched time.Time
	lastTry time.Time
	// lastOK is whether the fetch at lastTry succeeded.
	lastOK bool
	// inflight is closed when the fetch in progress ends; nil when none runs. The fetch runs without mu.
	inflight chan struct{}
}

// NewGitHubVerifier needs the per-environment audience, the one platform workflow at a pinned ref
// (owner/repo/.github/workflows/x.yml@refs/tags/v1, F140), the commit that ref must resolve to (a tag can move)
// and the org id. Any of them missing is an error.
func NewGitHubVerifier(jwksURL, audience, workflow, workflowSHA string, orgID int64) (*GitHubVerifier, error) {
	if audience == "" || orgID <= 0 {
		return nil, errors.New("fleet-ci needs FLEET_CI_GITHUB_AUDIENCE and FLEET_GITHUB_ORG_ID")
	}
	if !workflowRef.MatchString(workflow) {
		return nil, errors.New("FLEET_CI_WORKFLOW_REF must be owner/repo/.github/workflows/<file>.yml@refs/tags/<tag> or @<commit sha>")
	}
	shas := map[string]time.Time{}
	for s := range strings.SplitSeq(workflowSHA, ",") {
		sha, until, dated := strings.Cut(strings.TrimSpace(s), "@")
		var end time.Time
		if dated {
			d, err := time.Parse(time.DateOnly, until)
			// The year bound also keeps end off the zero time, which means "no end".
			if err != nil || d.Year() < 2000 {
				return nil, errors.New("FLEET_CI_WORKFLOW_SHAS: an expiry must be sha@YYYY-MM-DD")
			}
			end = d.AddDate(0, 0, 1)
		}
		if _, dup := shas[sha]; dup || !sha40.MatchString(sha) {
			return nil, errors.New("FLEET_CI_WORKFLOW_SHAS must be a comma-separated list of distinct 40-hex commit shas, each optionally @YYYY-MM-DD")
		}
		shas[sha] = end
	}
	return &GitHubVerifier{jwksURL: jwksURL, audience: audience, workflowRef: workflow, workflowSHAs: shas, orgID: orgID,
		client: &http.Client{Timeout: githubTimeout}, now: time.Now}, nil
}

// Verify returns the claims of a valid token. ErrUnauthorized: anything wrong with the token (401).
// ErrGitHubForbidden: event, ref or workflow not allowed (403). ErrJWKSUnavailable: 503.
func (v *GitHubVerifier) Verify(ctx context.Context, raw string) (*GitHubClaims, error) {
	parts := strings.Split(raw, ".")
	if len(raw) > 16*1024 || len(parts) != 3 {
		return nil, Deny("token_format", ErrUnauthorized)
	}
	var hdr struct {
		Alg  string          `json:"alg"`
		Kid  string          `json:"kid"`
		Crit json.RawMessage `json:"crit"`
	}
	if !b64JSON(parts[0], &hdr) || hdr.Alg != "RS256" || hdr.Kid == "" || hdr.Crit != nil {
		return nil, Deny("token_header", ErrUnauthorized)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, Deny("signature", ErrUnauthorized)
	}
	key, err := v.key(ctx, hdr.Kid)
	if err != nil {
		return nil, Deny("kid", err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig) != nil {
		return nil, Deny("signature", ErrUnauthorized)
	}
	var c struct {
		Iss            string `json:"iss"`
		Aud            string `json:"aud"` // one string only: an array could name dev and prod
		Exp            int64  `json:"exp"`
		Nbf            int64  `json:"nbf"`
		Iat            int64  `json:"iat"`
		JTI            string `json:"jti"`
		RepositoryID   string `json:"repository_id"`
		OwnerID        string `json:"repository_owner_id"`
		Repository     string `json:"repository"`
		Ref            string `json:"ref"`
		RefType        string `json:"ref_type"`
		SHA            string `json:"sha"`
		EventName      string `json:"event_name"`
		JobWorkflowRef string `json:"job_workflow_ref"`
		JobWorkflowSHA string `json:"job_workflow_sha"`
		RunnerEnv      string `json:"runner_environment"`
		RunID          string `json:"run_id"`
		RunAttempt     string `json:"run_attempt"`
		RefProtected   string `json:"ref_protected"`
		ActorID        string `json:"actor_id"`
	}
	if !b64JSON(parts[1], &c) {
		return nil, Deny("claims_format", ErrUnauthorized)
	}
	now := v.now().Unix()
	skew := int64(GitHubSkew / time.Second)
	repoID, err1 := strconv.ParseInt(c.RepositoryID, 10, 64)
	ownerID, err2 := strconv.ParseInt(c.OwnerID, 10, 64)
	actorID, err3 := strconv.ParseInt(c.ActorID, 10, 64)
	deny := func(check string, err error) error {
		return &DenyError{Check: check, Err: err, RepositoryID: c.RepositoryID, Ref: c.Ref, EventName: c.EventName,
			JobWorkflowRef: c.JobWorkflowRef, JobWorkflowSHA: c.JobWorkflowSHA}
	}
	switch {
	case c.Iss != GitHubIssuer:
		return nil, deny("issuer", ErrUnauthorized)
	case c.Aud != v.audience:
		return nil, deny("audience", ErrUnauthorized)
	case c.Exp <= 0 || c.Iat <= 0 || c.Nbf <= 0,
		now > c.Exp+skew, now < c.Nbf-skew, now < c.Iat-skew,
		c.Exp <= c.Iat || c.Exp-c.Iat > int64(githubMaxLife/time.Second):
		return nil, deny("token_time", ErrUnauthorized)
	case err2 != nil || ownerID != v.orgID:
		return nil, deny("repository_owner", ErrUnauthorized)
	case err1 != nil || repoID <= 0, err3 != nil || actorID <= 0,
		c.RefProtected != "true" && c.RefProtected != "false",
		c.JTI == "" || len(c.JTI) > 256,
		!sha40.MatchString(c.SHA):
		return nil, deny("claims_invalid", ErrUnauthorized)
	}
	// Contract §2.7 event gate, then the one platform workflow (F140).
	push := (c.EventName == "push" || c.EventName == "workflow_dispatch") && c.RefType == "branch" && strings.HasPrefix(c.Ref, "refs/heads/")
	pr := c.EventName == "pull_request" && pullMergeRef.MatchString(c.Ref)
	// A same-org reusable workflow can run on the caller's self-hosted runners; only GitHub's own may mint here.
	if !push && !pr {
		return nil, deny("event", ErrGitHubForbidden)
	}
	if c.RunnerEnv != "github-hosted" {
		return nil, deny("runner_environment", ErrGitHubForbidden)
	}
	if c.JobWorkflowRef != v.workflowRef {
		return nil, deny("workflow_ref", ErrWorkflowNotAllowed)
	}
	if !v.workflowAllowed(c.JobWorkflowSHA) {
		return nil, deny("workflow_sha", ErrWorkflowNotAllowed)
	}
	return &GitHubClaims{JTI: c.JTI, RepositoryID: repoID, RepositoryOwnerID: ownerID, Repository: c.Repository, Ref: c.Ref,
		RefType: c.RefType, SHA: c.SHA, EventName: c.EventName, JobWorkflowRef: c.JobWorkflowRef, JobWorkflowSHA: c.JobWorkflowSHA,
		RunID: c.RunID, RunAttempt: c.RunAttempt, RefProtected: c.RefProtected == "true", ActorID: actorID, IssuedAt: time.Unix(c.Iat, 0), Expiry: time.Unix(c.Exp, 0)}, nil
}

// DenyError names the guard that refused a CI request, for the log only; errors.Is still matches Err, so the
// response is the sentinel's. The claim fields are raw token values: sanitise before logging.
type DenyError struct {
	Check          string
	Err            error
	RepositoryID   string
	Ref            string
	EventName      string
	JobWorkflowRef string
	JobWorkflowSHA string
}

func (e *DenyError) Error() string { return e.Check + ": " + e.Err.Error() }
func (e *DenyError) Unwrap() error { return e.Err }

// Deny wraps err with the name of the guard that refused.
func Deny(check string, err error) error { return &DenyError{Check: check, Err: err} }

func b64JSON(s string, v any) bool {
	b, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && json.Unmarshal(b, v) == nil
}

// key returns the key for kid. One fetch runs at a time, without holding mu, and at most one starts per
// minute, whatever the cause, so an unknown kid cannot cause a refetch storm and a slow GitHub does not block
// cached hits. A failed fetch keeps the cached set. A cache older than jwksTTL is not valid.
func (v *GitHubVerifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	for v.inflight != nil {
		if k, ok := v.keys[kid]; ok && v.now().Sub(v.fetched) < jwksTTL {
			v.mu.Unlock()
			return k, nil
		}
		wait := v.inflight
		v.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ErrJWKSUnavailable
		}
		v.mu.Lock()
	}
	defer v.mu.Unlock()
	now := v.now()
	valid := v.keys != nil && now.Sub(v.fetched) < jwksTTL
	if k, ok := v.keys[kid]; ok && valid {
		return k, nil
	}
	if v.lastTry.IsZero() || now.Sub(v.lastTry) >= jwksRefetchGap {
		v.lastTry = now
		done := make(chan struct{})
		v.inflight = done
		keys, err := v.fetchUnlocked(ctx, done)
		v.lastOK = err == nil
		if err != nil {
			slog.Warn("github jwks fetch failed", "error", err)
		} else {
			v.keys, v.fetched, valid = keys, now, true
		}
	}
	if !valid {
		return nil, ErrJWKSUnavailable
	}
	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	// Unknown only if the last fetch succeeded and lacks it; after a failed fetch the key may be new: 503.
	if !v.lastOK {
		return nil, ErrJWKSUnavailable
	}
	return nil, ErrUnauthorized
}

// fetchUnlocked runs fetch without mu; the caller holds mu and gets it back, inflight cleared and done
// closed, even if fetch panics.
func (v *GitHubVerifier) fetchUnlocked(ctx context.Context, done chan struct{}) (map[string]*rsa.PublicKey, error) {
	v.mu.Unlock()
	defer func() {
		v.mu.Lock()
		v.inflight = nil
		close(done)
	}()
	// Detached from the request: a cancelled caller must not burn the once-a-minute fetch.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), githubTimeout)
	defer cancel()
	return v.fetch(fctx)
}

func (v *GitHubVerifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := v.client.Do(req) //nolint:gosec // fixed URL from config
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var set struct {
		Keys []struct {
			Kty, Kid, Use, Alg, N, E string
		} `json:"keys"`
	}
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || k.Kid == "" || (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != "RS256") {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		if pub.N.BitLen() < 2048 || pub.E < 3 || pub.E%2 == 0 {
			continue
		}
		if _, dup := keys[k.Kid]; dup {
			return nil, fmt.Errorf("duplicate kid %q", k.Kid)
		}
		keys[k.Kid] = pub
	}
	if len(keys) == 0 {
		return nil, errors.New("no usable RS256 keys")
	}
	return keys, nil
}

// WorkflowAllowed is workflowAllowed for a token verified earlier: applysets re-checks it before a replay.
func (v *GitHubVerifier) WorkflowAllowed(sha string) bool { return v.workflowAllowed(sha) }

// workflowAllowed reports whether sha is on the allow-list and, if it carries an expiry date, that day has not ended (UTC).
func (v *GitHubVerifier) workflowAllowed(sha string) bool {
	end, ok := v.workflowSHAs[sha]
	return ok && (end.IsZero() || v.now().Before(end))
}
