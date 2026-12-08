package vertexproxy

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Key handling for Substrate actor JWTs, per agent-substrate/substrate docs/guides/actor-jwts.md (verifying a token,
// header, claims, discovery document and key set).
const (
	keyTTL         = 10 * time.Minute // cached keys are used this long after the last good fetch, then refetched or refused
	refetchEvery   = time.Minute      // at most one key set fetch per minute for an unknown kid
	retryExpired   = 5 * time.Second  // after keyTTL, a failed refetch is retried at most this often; calls fail meanwhile
	fetchTimeout   = 10 * time.Second // a key set fetch runs detached from the caller, bounded by this
	maxTokenBytes  = 8 << 10
	maxIssuerBytes = 1 << 20
)

// ActorVerifier checks an actor JWT's signature against the pinned issuer's keys. It returns claims; Config.claimsOK
// checks what they say.
type ActorVerifier struct {
	issuer  string
	jwksURI string
	client  *http.Client
	now     func() time.Time

	fetchMu sync.Mutex // one key set fetch at a time; held across the fetch

	// mu guards the cache and is never held during I/O, so cached keys serve while a fetch runs.
	mu      sync.Mutex
	keys    map[string]crypto.PublicKey
	fetched time.Time // last good key set fetch
	tried   time.Time // last finished fetch, good or not
	unknown time.Time // last fetch started for an unknown kid
}

// NewActorVerifier reads the issuer's discovery document and key set once. Any failure stops startup.
// issuer must be https:// and a host only, as Substrate issues it.
func NewActorVerifier(ctx context.Context, issuer string, client *http.Client, now func() time.Time) (*ActorVerifier, error) {
	u, err := url.Parse(issuer)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		strings.ContainsAny(issuer, "#?") {
		return nil, errors.New("actor JWT issuer must be https://<host> with nothing after the host")
	}
	if now == nil {
		now = time.Now
	}
	v := &ActorVerifier{issuer: issuer, client: client, now: now}
	var doc struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := v.getJSON(ctx, issuer+"/.well-known/openid-configuration", &doc); err != nil {
		return nil, fmt.Errorf("actor JWT discovery: %w", err)
	}
	ju, err := url.Parse(doc.JWKSURI)
	if doc.Issuer != issuer || err != nil || ju.Scheme != "https" || ju.Host != u.Host || ju.User != nil {
		return nil, errors.New("actor JWT discovery: issuer or jwks_uri does not match the pinned issuer")
	}
	v.jwksURI = doc.JWKSURI
	keys, err := v.fetchKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("actor JWT key set: %w", err)
	}
	v.keys, v.fetched, v.tried = keys, now(), now()
	return v, nil
}

func (v *ActorVerifier) getJSON(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := v.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxIssuerBytes+1))
	if err != nil {
		return err
	}
	if len(b) > maxIssuerBytes {
		return errors.New("answer too large")
	}
	return json.Unmarshal(b, out)
}

// fetchKeys reads and parses the key set. It touches no verifier state.
func (v *ActorVerifier) fetchKeys(ctx context.Context) (map[string]crypto.PublicKey, error) {
	var set struct {
		Keys []struct {
			Kty, Kid, Use, Alg, Crv, X, Y, N, E string
		} `json:"keys"`
	}
	if err := v.getJSON(ctx, v.jwksURI, &set); err != nil {
		return nil, err
	}
	keys := map[string]crypto.PublicKey{}
	for _, k := range set.Keys {
		if k.Kid == "" || (k.Use != "" && k.Use != "sig") {
			continue
		}
		var pub crypto.PublicKey
		switch {
		case k.Alg == "ES256" && k.Kty == "EC" && k.Crv == "P-256":
			x, y := b64int(k.X), b64int(k.Y)
			if x == nil || y == nil {
				continue
			}
			p := &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}
			if _, err := p.ECDH(); err != nil { // not on the curve
				continue
			}
			pub = p
		case k.Alg == "RS256" && k.Kty == "RSA":
			n, e := b64int(k.N), b64int(k.E)
			if n == nil || e == nil || n.BitLen() < 2048 || !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 {
				continue
			}
			pub = &rsa.PublicKey{N: n, E: int(e.Int64())}
		default:
			continue // any other algorithm, HS* included, never verifies anything
		}
		keys[k.Kid] = pub
	}
	if len(keys) == 0 {
		return nil, errors.New("no usable ES256 or RS256 key")
	}
	return keys, nil
}

func b64int(s string) *big.Int {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) == 0 {
		return nil
	}
	return new(big.Int).SetBytes(b)
}

// errKeysExpired: the cached keys are past keyTTL and no fresh key set is available. An outage (503).
var errKeysExpired = errors.New("actor JWT keys expired")

// lookup reads the cache.
func (v *ActorVerifier) lookup(kid string) (k crypto.PublicKey, ok, fresh bool) {
	k, ok = v.keys[kid]
	return k, ok, v.now().Sub(v.fetched) < keyTTL
}

// key returns the key for kid. A fresh cached key never waits on I/O. Otherwise the caller takes fetchMu, so
// fetches run one at a time, and re-reads the cache first: a fetch that finished while it waited may have the key.
// Keys past keyTTL are refetched at most every retryExpired. An unknown kid starts at most one fetch a minute,
// also after keyTTL. Past a limit, stale keys are an outage (errKeysExpired) and a fresh set without the kid is
// ErrInvalidToken.
func (v *ActorVerifier) key(ctx context.Context, kid string) (crypto.PublicKey, error) {
	v.mu.Lock()
	k, ok, fresh := v.lookup(kid)
	v.mu.Unlock()
	if ok && fresh {
		return k, nil
	}
	v.fetchMu.Lock()
	defer v.fetchMu.Unlock()
	v.mu.Lock()
	k, ok, fresh = v.lookup(kid)
	now := v.now()
	switch {
	case ok && fresh:
		v.mu.Unlock()
		return k, nil
	case ok && now.Sub(v.tried) < retryExpired, !ok && now.Sub(v.unknown) < refetchEvery:
		v.mu.Unlock()
		if fresh {
			return nil, ErrInvalidToken
		}
		return nil, errKeysExpired
	case !ok:
		v.unknown = now
	}
	v.mu.Unlock()
	// Detached from the caller, so one that gives up neither aborts the fetch nor wastes the budget it used.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fetchTimeout)
	keys, err := v.fetchKeys(fctx)
	cancel()
	v.mu.Lock()
	defer v.mu.Unlock()
	v.tried = v.now()
	if err != nil {
		return nil, fmt.Errorf("actor JWT key set: %w", err)
	}
	v.keys, v.fetched = keys, v.tried
	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, ErrInvalidToken
}

// Verify checks the compact JWS: a known kid and a valid ES256 or RS256 signature by that key.
func (v *ActorVerifier) Verify(ctx context.Context, bearer string) (Claims, error) {
	if len(bearer) > maxTokenBytes {
		return Claims{}, ErrInvalidToken
	}
	parts := strings.Split(bearer, ".")
	if len(parts) != 3 {
		return Claims{}, ErrInvalidToken
	}
	// JOSE member names are case-sensitive; encoding/json structs are not, so read exact keys from a map.
	hdr, ok := members(parts[0])
	alg, kid := str(hdr, "alg"), str(hdr, "kid")
	rawTyp, hasTyp := hdr["typ"]
	_, crit := hdr["crit"]
	if !ok || crit || kid == "" || (hasTyp && (json.Unmarshal(rawTyp, new(string)) != nil || str(hdr, "typ") != "JWT")) {
		return Claims{}, ErrInvalidToken
	}
	// Before any key lookup, so a token with a foreign alg cannot spend the key set fetch budget.
	if alg != "ES256" && alg != "RS256" {
		return Claims{}, ErrInvalidToken
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Claims{}, ErrInvalidToken
	}
	k, err := v.key(ctx, kid)
	if err != nil {
		return Claims{}, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !verifySig(alg, k, digest[:], sig) {
		return Claims{}, ErrInvalidToken
	}
	c, ok := members(parts[1])
	var aud audience
	exp, okExp := intMember(c, "exp")
	nbf, okNbf := intMember(c, "nbf")
	if !ok || !okExp || !okNbf || json.Unmarshal(c["aud"], &aud) != nil {
		return Claims{}, ErrInvalidToken
	}
	return Claims{Issuer: str(c, "iss"), Subject: str(c, "sub"), Audience: aud, NotBefore: time.Unix(nbf, 0), Expires: time.Unix(exp, 0)}, nil
}

// members decodes one base64url JSON object segment into its members, keyed by exact name.
func members(seg string) (map[string]json.RawMessage, bool) {
	b, err := base64.RawURLEncoding.DecodeString(seg)
	var m map[string]json.RawMessage
	if err != nil || json.Unmarshal(b, &m) != nil || m == nil {
		return nil, false
	}
	return m, true
}

// intMember is a required integer member: missing, null, a float or any other type is false.
func intMember(m map[string]json.RawMessage, name string) (int64, bool) {
	var n *int64
	if json.Unmarshal(m[name], &n) != nil || n == nil {
		return 0, false
	}
	return *n, true
}

// str is the member's string value, or "" when it is missing or not a string.
func str(m map[string]json.RawMessage, name string) string {
	var s string
	if json.Unmarshal(m[name], &s) != nil {
		return ""
	}
	return s
}

func verifySig(alg string, key crypto.PublicKey, digest, sig []byte) bool {
	switch alg {
	case "ES256":
		pub, ok := key.(*ecdsa.PublicKey)
		if !ok || len(sig) != 64 { // JWS ES256 is r||s, 32 bytes each
			return false
		}
		return ecdsa.Verify(pub, digest, new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
	case "RS256":
		pub, ok := key.(*rsa.PublicKey)
		return ok && rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest, sig) == nil
	}
	return false
}

// audience accepts the JSON array Substrate sends and a single string.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*a = []string{one}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(a))
}
