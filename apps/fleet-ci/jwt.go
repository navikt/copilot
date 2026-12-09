package main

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
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	githubIssuer   = "https://token.actions.githubusercontent.com"
	githubJWKSURL  = githubIssuer + "/.well-known/jwks"
	clockSkew      = 60 * time.Second
	maxTokenLife   = 600
	jwksRefetchGap = time.Minute
	// A cached key set older than this is refreshed on the next request, so a
	// key GitHub removed stops verifying.
	jwksRefreshAge = time.Hour
	// Past this age the cache no longer counts as valid (contract §2 check 3a).
	jwksMaxAge   = 24 * time.Hour
	maxJWKSBytes = 1 << 20
	// jwksFetchTimeout is part of the request budget in main.go.
	jwksFetchTimeout = 5 * time.Second
	maxTokenLen      = 16 << 10
	// maxClaimTime bounds exp, nbf and iat (year ~36800) so no sum or difference below overflows.
	maxClaimTime = 1 << 40
)

var (
	errTokenInvalid    = errors.New("token invalid")
	errJWKSUnavailable = errors.New("jwks unavailable")
	pullMergeRef       = regexp.MustCompile(`^refs/pull/[0-9]+/merge$`)
)

// claims holds the GitHub OIDC claims fleet-ci reads. GitHub sends the ids as strings.
type claims struct {
	Iss               string          `json:"iss"`
	Aud               json.RawMessage `json:"aud"`
	Exp               *int64          `json:"exp"`
	Nbf               *int64          `json:"nbf"`
	Iat               *int64          `json:"iat"`
	RepositoryOwnerID string          `json:"repository_owner_id"`
	RepositoryID      string          `json:"repository_id"`
	RunID             string          `json:"run_id"`
	SHA               string          `json:"sha"`
	EventName         string          `json:"event_name"`
	Ref               string          `json:"ref"`
	RefType           string          `json:"ref_type"`
}

// jwks caches GitHub's signing keys. Unknown kids trigger at most one fetch per
// jwksRefetchGap, across all requests.
type jwks struct {
	url    string
	client *http.Client
	now    func() time.Time

	fetching chan struct{} // capacity 1: the fetch in progress
	onWait   func()        // test hook: called when a miss starts waiting for a fetch

	mu         sync.Mutex
	keys       map[string]*rsa.PublicKey
	fetchedAt  time.Time // last successful fetch
	triedAt    time.Time // last attempt, successful or not
	lastFailed bool      // the last attempt failed
}

func (j *jwks) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	j.mu.Lock()
	now := j.now()
	k, ok := j.keys[kid]
	fresh := !j.fetchedAt.IsZero() && now.Sub(j.fetchedAt) < jwksRefreshAge
	j.mu.Unlock()
	if ok && fresh {
		return k, nil
	}
	// A miss waits for any fetch in flight, then reads the cache again.
	if err := j.refresh(ctx, now); err != nil {
		return nil, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	k, ok = j.keys[kid]
	// A kid is unknown only if the last fetch succeeded and lacks it.
	if j.fetchedAt.IsZero() || now.Sub(j.fetchedAt) >= jwksMaxAge || (!ok && j.lastFailed) {
		return nil, errJWKSUnavailable
	}
	if !ok {
		return nil, errTokenInvalid
	}
	return k, nil
}

// refresh fetches the key set unless another caller fetched within
// jwksRefetchGap. j.fetching serialises fetches without holding j.mu, so hits
// on known keys go on during a fetch. Only the wait honours ctx; the fetch has
// its own deadline, so a caller that hangs up does not cancel it for others.
func (j *jwks) refresh(ctx context.Context, now time.Time) error {
	select {
	case j.fetching <- struct{}{}:
	default:
		if j.onWait != nil {
			j.onWait()
		}
		select {
		case j.fetching <- struct{}{}:
		case <-ctx.Done():
			return errJWKSUnavailable
		}
	}
	defer func() { <-j.fetching }()
	j.mu.Lock()
	if now.Sub(j.triedAt) < jwksRefetchGap {
		j.mu.Unlock()
		return nil
	}
	j.triedAt = now
	j.mu.Unlock()
	keys, err := j.fetch(context.WithoutCancel(ctx))
	j.mu.Lock()
	j.lastFailed = err != nil
	if err == nil {
		j.keys, j.fetchedAt = keys, now
	}
	j.mu.Unlock()
	return nil
}

func (j *jwks) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	ctx, cancel := context.WithTimeout(ctx, jwksFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, j.url, http.NoBody)
	if err != nil {
		return nil, err
	}
	resp, err := j.client.Do(req) //nolint:gosec // fixed GitHub JWKS URL
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks status %d", resp.StatusCode)
	}
	var set struct {
		Keys []struct {
			Kty, Kid, Use, Alg, N, E string
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJWKSBytes)).Decode(&set); err != nil {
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
		if pub.N.BitLen() < 2048 || pub.E < 3 {
			continue
		}
		keys[k.Kid] = pub
	}
	if len(keys) == 0 {
		return nil, errors.New("jwks has no usable keys")
	}
	return keys, nil
}

// verify checks signature (RS256 only) and the claims of contract §2 check 3-4.
func verify(ctx context.Context, ks *jwks, token, audience string, now time.Time) (*claims, error) {
	if len(token) > maxTokenLen {
		return nil, errTokenInvalid
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errTokenInvalid
	}
	var hdr struct {
		Alg, Kid string
		Crit     json.RawMessage
	}
	if err := decodeSegment(parts[0], &hdr); err != nil || hdr.Alg != "RS256" || hdr.Kid == "" || hdr.Crit != nil {
		return nil, errTokenInvalid
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(parts[2])
	if err != nil {
		return nil, errTokenInvalid
	}
	pub, err := ks.key(ctx, hdr.Kid)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig) != nil {
		return nil, errTokenInvalid
	}
	var c claims
	if decodeSegment(parts[1], &c) != nil {
		return nil, errTokenInvalid
	}
	if c.Iss != githubIssuer || !audMatches(c.Aud, audience) || c.Exp == nil || c.Nbf == nil || c.Iat == nil {
		return nil, errTokenInvalid
	}
	for _, v := range []int64{*c.Exp, *c.Nbf, *c.Iat} {
		if v <= 0 || v >= maxClaimTime {
			return nil, errTokenInvalid
		}
	}
	t := now.Unix()
	skew := int64(clockSkew / time.Second)
	if *c.Exp+skew <= t || *c.Nbf-skew > t || *c.Exp-*c.Iat > maxTokenLife || *c.Exp <= *c.Iat {
		return nil, errTokenInvalid
	}
	return &c, nil
}

// audMatches accepts aud as the exact string, or an array holding only that string.
func audMatches(raw json.RawMessage, want string) bool {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s == want
	}
	var arr []string
	return json.Unmarshal(raw, &arr) == nil && len(arr) == 1 && arr[0] == want
}

func decodeSegment(seg string, v any) error {
	b, err := base64.RawURLEncoding.Strict().DecodeString(seg)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// eventAllowed is contract §2 check 7.
func eventAllowed(c *claims) bool {
	switch c.EventName {
	case "push", "workflow_dispatch":
		return c.RefType == "branch" && strings.HasPrefix(c.Ref, "refs/heads/")
	case "pull_request":
		return pullMergeRef.MatchString(c.Ref)
	}
	return false
}
