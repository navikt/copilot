package vertexproxy

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var b64 = base64.RawURLEncoding

type issuer struct {
	srv       *httptest.Server
	ec        *ecdsa.PrivateKey
	rs        *rsa.PrivateKey
	mu        sync.Mutex
	keys      []map[string]string
	down      atomic.Bool
	jwksHits  atomic.Int32
	docIssuer string        // "" serves the server's own URL
	docJWKS   string        // "" serves the server's own key set URL
	gate      chan struct{} // when set, key set requests wait on it
}

func newIssuer(t *testing.T) *issuer {
	t.Helper()
	is := &issuer{}
	is.ec, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	is.rs, _ = rsa.GenerateKey(rand.Reader, 2048)
	is.keys = []map[string]string{
		{"kty": "EC", "kid": "ec1", "use": "sig", "alg": "ES256", "crv": "P-256", "x": b64.EncodeToString(is.ec.X.FillBytes(make([]byte, 32))), "y": b64.EncodeToString(is.ec.Y.FillBytes(make([]byte, 32)))},
		{"kty": "RSA", "kid": "rs1", "use": "sig", "alg": "RS256", "n": b64.EncodeToString(is.rs.N.Bytes()), "e": b64.EncodeToString(big.NewInt(int64(is.rs.E)).Bytes())},
	}
	is.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/openid/v1/jwks" {
			is.jwksHits.Add(1)
			if is.gate != nil {
				<-is.gate
			}
		}
		if is.down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			iss := is.docIssuer
			if iss == "" {
				iss = is.srv.URL
			}
			jwks := is.docJWKS
			if jwks == "" {
				jwks = is.srv.URL + "/openid/v1/jwks"
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": iss, "jwks_uri": jwks})
		case "/openid/v1/jwks":
			is.mu.Lock()
			defer is.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": is.keys})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(is.srv.Close)
	return is
}

func (is *issuer) claims() map[string]any {
	return map[string]any{"iss": is.srv.URL, "sub": "actor/fleet-copilot/j-7-1", "aud": []string{"aud"},
		"nbf": t0.Add(-5 * time.Minute).Unix(), "exp": t0.Add(15 * time.Minute).Unix()}
}

// sign builds a compact JWS. alg ES256/RS256 sign with the issuer's keys; HS256 uses the RSA modulus as the MAC key
// (the classic alg confusion); none leaves the signature empty.
func (is *issuer) sign(alg, kid string, claims map[string]any) string {
	return is.signAs(alg, alg, kid, claims)
}

// signAs puts hdrAlg in the header and signs the result with signer, so the signature is valid for the header
// actually sent and only the alg check can refuse it.
func (is *issuer) signAs(hdrAlg, signer, kid string, claims map[string]any) string {
	h, _ := json.Marshal(map[string]string{"alg": hdrAlg, "kid": kid, "typ": "JWT"})
	p, _ := json.Marshal(claims)
	in := b64.EncodeToString(h) + "." + b64.EncodeToString(p)
	d := sha256.Sum256([]byte(in))
	var sig []byte
	switch signer {
	case "ES256":
		r, s, _ := ecdsa.Sign(rand.Reader, is.ec, d[:])
		sig = append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	case "RS256":
		sig, _ = rsa.SignPKCS1v15(rand.Reader, is.rs, crypto.SHA256, d[:])
	case "HS256":
		m := hmac.New(sha256.New, is.rs.N.Bytes())
		m.Write([]byte(in))
		sig = m.Sum(nil)
	}
	return in + "." + b64.EncodeToString(sig)
}

func newTestVerifier(t *testing.T, is *issuer, now *time.Time) *ActorVerifier {
	t.Helper()
	v, err := NewActorVerifier(t.Context(), is.srv.URL, is.srv.Client(), func() time.Time { return *now })
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestActorVerifierAcceptsBothAlgs(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	for alg, kid := range map[string]string{"ES256": "ec1", "RS256": "rs1"} {
		cl, err := v.Verify(t.Context(), is.sign(alg, kid, is.claims()))
		if err != nil {
			t.Fatalf("%s: %v", alg, err)
		}
		a, ok := Config{Issuer: is.srv.URL, Audience: "aud"}.actor(cl, now)
		if !ok || a != (Actor{Team: "copilot", JobID: "7", Attempt: "1"}) {
			t.Errorf("%s: claims %+v gave %+v %v", alg, cl, a, ok)
		}
	}
}

// Guard: the signature. A changed payload or signature byte is refused.
func TestActorVerifierSignature(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	for _, alg := range []string{"ES256", "RS256"} {
		kid := map[string]string{"ES256": "ec1", "RS256": "rs1"}[alg]
		tok := is.sign(alg, kid, is.claims())
		parts := strings.Split(tok, ".")
		c := is.claims()
		c["sub"] = "actor/fleet-copilot/j-7-2"
		p, _ := json.Marshal(c)
		swapped := parts[0] + "." + b64.EncodeToString(p) + "." + parts[2]
		sig, _ := b64.DecodeString(parts[2])
		sig[len(sig)-1] ^= 1
		flipped := parts[0] + "." + parts[1] + "." + b64.EncodeToString(sig)
		for name, bad := range map[string]string{"payload": swapped, "signature": flipped} {
			if _, err := v.Verify(t.Context(), bad); !errors.Is(err, ErrInvalidToken) {
				t.Errorf("%s %s: %v, want ErrInvalidToken", alg, name, err)
			}
		}
	}
}

// Guard: alg allowlist before key lookup. Each token is validly signed over the header it carries (RS256 or ES256
// key), so only the alg check refuses it; a foreign alg with an unknown kid starts no key set fetch.
func TestActorVerifierAlg(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	start := is.jwksHits.Load()
	for name, tok := range map[string]string{
		"none":          is.signAs("none", "RS256", "rs1", is.claims()),
		"lowercase alg": is.signAs("rs256", "RS256", "rs1", is.claims()),
		"PS256":         is.signAs("PS256", "RS256", "rs1", is.claims()),
		"HS256":         is.signAs("HS256", "RS256", "rs1", is.claims()),
		"ES384":         is.signAs("ES384", "ES256", "ec1", is.claims()),
		"none new kid":  is.signAs("none", "none", "new-kid", is.claims()),
		"HS256 new kid": is.signAs("HS256", "HS256", "new-kid-2", is.claims()),
	} {
		if _, err := v.Verify(t.Context(), tok); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: %v, want ErrInvalidToken", name, err)
		}
	}
	if n := is.jwksHits.Load() - start; n != 0 {
		t.Errorf("foreign alg started %d key set fetches", n)
	}
}

// Guard: the key type must match the alg (no RS256 under an EC key, no HS256 keyed with the RSA modulus).
func TestActorVerifierKeyTypeMatchesAlg(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	for name, tok := range map[string]string{
		"RS256 on ec": is.signAs("RS256", "RS256", "ec1", is.claims()),
		"ES256 on rs": is.signAs("ES256", "ES256", "rs1", is.claims()),
		"two parts":   strings.Join(strings.Split(is.sign("RS256", "rs1", is.claims()), ".")[:2], "."),
		"oversize":    strings.Repeat("a", maxTokenBytes+1),
	} {
		if _, err := v.Verify(t.Context(), tok); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: %v, want ErrInvalidToken", name, err)
		}
	}
}

// Guard: JOSE member names are exact. A validly signed token whose required claim is only in another case is
// refused, and an uppercase header alg does not count.
func TestActorVerifierExactMemberNames(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	c := Config{Issuer: is.srv.URL, Audience: "aud"}
	for _, name := range []string{"iss", "sub", "aud"} {
		cl := is.claims()
		cl[strings.ToUpper(name)] = cl[name]
		delete(cl, name)
		got, err := v.Verify(t.Context(), is.sign("ES256", "ec1", cl))
		if _, ok := c.actor(got, now); err == nil && ok {
			t.Errorf("%s only as %s: accepted", name, strings.ToUpper(name))
		}
	}
	for _, name := range []string{"exp", "nbf"} {
		cl := is.claims()
		cl[strings.ToUpper(name)] = cl[name]
		delete(cl, name)
		if _, err := v.Verify(t.Context(), is.sign("ES256", "ec1", cl)); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s only as %s: %v, want ErrInvalidToken", name, strings.ToUpper(name), err)
		}
	}
	// Correctly signed over this exact header, so only the member-name check refuses it.
	if _, err := v.Verify(t.Context(), signRaw(is.ec, map[string]any{"ALG": "ES256", "kid": "ec1"}, is.claims())); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("header ALG: %v", err)
	}
}

// Guard: exp and nbf are required integers. null, a string or a float is refused, never read as the epoch.
func TestActorVerifierTimeClaimsAreIntegers(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	for _, name := range []string{"exp", "nbf"} {
		for label, val := range map[string]any{"null": nil, "string": "1760401800", "float": 1760401800.5} {
			cl := is.claims()
			cl[name] = val
			if _, err := v.Verify(t.Context(), is.sign("ES256", "ec1", cl)); !errors.Is(err, ErrInvalidToken) {
				t.Errorf("%s %s: %v, want ErrInvalidToken", name, label, err)
			}
		}
	}
}

// Guard: typ, when present, is the string "JWT".
func TestActorVerifierTyp(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	for label, typ := range map[string]any{"number": 1, "null": nil, "object": map[string]any{}, "other": "at+jwt"} {
		if _, err := v.Verify(t.Context(), signRaw(is.ec, map[string]any{"alg": "ES256", "kid": "ec1", "typ": typ}, is.claims())); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("typ %s: %v, want ErrInvalidToken", label, err)
		}
	}
	if _, err := v.Verify(t.Context(), signRaw(is.ec, map[string]any{"alg": "ES256", "kid": "ec1"}, is.claims())); err != nil {
		t.Errorf("no typ: %v", err)
	}
}

// signRaw signs the exact header and claims given with an ES256 key.
func signRaw(k *ecdsa.PrivateKey, hdr, claims map[string]any) string {
	h, _ := json.Marshal(hdr)
	p, _ := json.Marshal(claims)
	in := b64.EncodeToString(h) + "." + b64.EncodeToString(p)
	d := sha256.Sum256([]byte(in))
	r, sv, _ := ecdsa.Sign(rand.Reader, k, d[:])
	return in + "." + b64.EncodeToString(append(r.FillBytes(make([]byte, 32)), sv.FillBytes(make([]byte, 32))...))
}

// Guard: an unknown kid starts at most one key set fetch a minute; a key published later is then accepted.
func TestActorVerifierUnknownKidRefetch(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	ec2 := is.addEC("ec2")
	start := is.jwksHits.Load()
	tok := is.signWith(ec2, "ec2", is.claims())
	if _, err := v.Verify(t.Context(), tok); err != nil || is.jwksHits.Load() != start+1 {
		t.Fatalf("new kid: %v, %d fetches", err, is.jwksHits.Load()-start)
	}
	ec3 := is.addEC("ec3")
	tok3 := is.signWith(ec3, "ec3", is.claims())
	for range 3 {
		if _, err := v.Verify(t.Context(), tok3); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("second new kid within a minute: %v", err)
		}
	}
	if n := is.jwksHits.Load() - start; n != 1 {
		t.Fatalf("unknown kids within a minute: %d fetches, want 1", n)
	}
	now = now.Add(refetchEvery)
	if _, err := v.Verify(t.Context(), tok3); err != nil || is.jwksHits.Load() != start+2 {
		t.Fatalf("after a minute: %v, %d fetches", err, is.jwksHits.Load()-start)
	}
}

// The unknown-kid limit also holds after keyTTL, while the issuer is down.
func TestActorVerifierUnknownKidLimitAfterTTL(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	is.down.Store(true)
	now = now.Add(keyTTL + time.Minute)
	start := is.jwksHits.Load()
	for i := range 5 {
		now = now.Add(retryExpired)
		_, _ = v.Verify(t.Context(), is.sign("ES256", "unknown-"+strconv.Itoa(i), is.claims()))
	}
	if n := is.jwksHits.Load() - start; n != 1 {
		t.Errorf("unknown kids after keyTTL: %d fetches in %v, want 1", n, 5*retryExpired)
	}
}

// Guard: no cache lock across I/O. A cached key verifies while a key set fetch for an unknown kid hangs, and a
// caller that gives up does not abort the fetch: its keys still land.
func TestActorVerifierCacheServesDuringFetch(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	ec2 := is.addEC("ec2")
	is.gate = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := v.Verify(ctx, is.signWith(ec2, "ec2", is.claims()))
		done <- err
	}()
	for is.jwksHits.Load() == 1 { // wait until the fetch is in flight
		time.Sleep(time.Millisecond)
	}
	fast := make(chan error, 1)
	go func() { _, err := v.Verify(t.Context(), is.sign("RS256", "rs1", is.claims())); fast <- err }()
	select {
	case err := <-fast:
		if err != nil {
			t.Fatalf("cached key during fetch: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cached key waited on the key set fetch")
	}
	cancel() // the caller gives up mid-fetch; the fetch is detached and still installs the key
	close(is.gate)
	if err := <-done; err != nil {
		t.Fatalf("fetch aborted by the caller's cancel: %v", err)
	}
	if _, err := v.Verify(t.Context(), is.signWith(ec2, "ec2", is.claims())); err != nil {
		t.Fatalf("new key not installed: %v", err)
	}
}

func (is *issuer) addEC(kid string) *ecdsa.PrivateKey {
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	is.mu.Lock()
	defer is.mu.Unlock()
	is.keys = append(is.keys, map[string]string{"kty": "EC", "kid": kid, "use": "sig", "alg": "ES256", "crv": "P-256",
		"x": b64.EncodeToString(k.X.FillBytes(make([]byte, 32))), "y": b64.EncodeToString(k.Y.FillBytes(make([]byte, 32)))})
	return k
}

func (is *issuer) signWith(k *ecdsa.PrivateKey, kid string, claims map[string]any) string {
	h, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": kid, "typ": "JWT"})
	p, _ := json.Marshal(claims)
	in := b64.EncodeToString(h) + "." + b64.EncodeToString(p)
	d := sha256.Sum256([]byte(in))
	r, sv, _ := ecdsa.Sign(rand.Reader, k, d[:])
	return in + "." + b64.EncodeToString(append(r.FillBytes(make([]byte, 32)), sv.FillBytes(make([]byte, 32))...))
}

// Keys are used until keyTTL after the last good fetch. Past that, with the issuer down, every token is an outage
// (not ErrInvalidToken), so the proxy answers 503 and admits nothing.
func TestActorVerifierKeysExpireClosed(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	tok := is.sign("ES256", "ec1", is.claims())
	is.down.Store(true)
	now = now.Add(keyTTL - time.Second)
	if _, err := v.Verify(t.Context(), tok); err != nil {
		t.Fatalf("cached key inside its TTL: %v", err)
	}
	now = now.Add(time.Second)
	if _, err := v.Verify(t.Context(), tok); err == nil || errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expired keys with the issuer down: %v, want an outage", err)
	}
	if _, err := v.Verify(t.Context(), tok); err == nil || errors.Is(err, ErrInvalidToken) {
		t.Fatalf("retry inside retryExpired: %v, want an outage", err)
	}
	is.down.Store(false)
	now = now.Add(retryExpired)
	if _, err := v.Verify(t.Context(), tok); err != nil {
		t.Fatalf("issuer back: %v", err)
	}
}

func TestNewActorVerifierRefuses(t *testing.T) {
	is := newIssuer(t)
	for name, iss := range map[string]string{
		"http":     strings.Replace(is.srv.URL, "https://", "http://", 1),
		"path":     is.srv.URL + "/x",
		"slash":    is.srv.URL + "/",
		"query":    is.srv.URL + "?a=b",
		"empty":    "",
		"userinfo": strings.Replace(is.srv.URL, "https://", "https://u@", 1),
		"bare #":   is.srv.URL + "#",
		"bare ?":   is.srv.URL + "?",
	} {
		// Refused by the shape check itself, before any request; a failed discovery would hide a missing check.
		if _, err := NewActorVerifier(t.Context(), iss, is.srv.Client(), nil); err == nil || !strings.Contains(err.Error(), "must be https://<host>") {
			t.Errorf("%s: issuer %q: %v", name, iss, err)
		}
	}
	is.docIssuer = "https://other.example"
	if _, err := NewActorVerifier(t.Context(), is.srv.URL, is.srv.Client(), nil); err == nil {
		t.Error("discovery document naming another issuer accepted")
	}
	is.docIssuer = ""
	other := newIssuer(t) // serves a valid key set, so only the host check can refuse it
	is.docJWKS = other.srv.URL + "/openid/v1/jwks"
	if _, err := NewActorVerifier(t.Context(), is.srv.URL, is.srv.Client(), nil); err == nil {
		t.Error("jwks_uri on another host accepted")
	}
	is.docJWKS = ""
	is.down.Store(true)
	if _, err := NewActorVerifier(t.Context(), is.srv.URL, is.srv.Client(), nil); err == nil {
		t.Error("issuer down at startup accepted")
	}
	is.down.Store(false)
	is.keys = []map[string]string{{"kty": "oct", "kid": "h", "alg": "HS256", "k": "c2VjcmV0"}}
	if _, err := NewActorVerifier(t.Context(), is.srv.URL, is.srv.Client(), nil); err == nil {
		t.Error("key set with only an HS256 key accepted")
	}
}

// Guard: past keyTTL, an unknown kid that the fetch limit holds back is an outage (503), not a bad token (401):
// with stale keys the verifier cannot say the kid is unknown.
func TestActorVerifierUnknownKidAfterTTLIsOutage(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	is.down.Store(true)
	now = now.Add(keyTTL)
	_, _ = v.Verify(t.Context(), is.sign("ES256", "unknown-1", is.claims())) // spends the unknown-kid fetch
	now = now.Add(retryExpired)
	_, err := v.Verify(t.Context(), is.sign("ES256", "unknown-2", is.claims()))
	if err == nil || errors.Is(err, ErrInvalidToken) || !errors.Is(err, errKeysExpired) {
		t.Errorf("unknown kid past keyTTL, inside the limit: %v, want errKeysExpired", err)
	}
}
