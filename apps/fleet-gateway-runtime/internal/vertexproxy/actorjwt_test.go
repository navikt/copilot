package vertexproxy

import (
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
	docIssuer string // "" serves the server's own URL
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
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": iss, "jwks_uri": is.srv.URL + "/openid/v1/jwks"})
		case "/openid/v1/jwks":
			is.jwksHits.Add(1)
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
	h, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid, "typ": "JWT"})
	p, _ := json.Marshal(claims)
	in := b64.EncodeToString(h) + "." + b64.EncodeToString(p)
	d := sha256.Sum256([]byte(in))
	var sig []byte
	switch alg {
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

// Guard: alg. none, HS256 keyed with the public RSA modulus, and an alg that does not match the key are refused.
func TestActorVerifierAlg(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	for name, tok := range map[string]string{
		"none":           is.sign("none", "rs1", is.claims()),
		"HS256 on rsa":   is.sign("HS256", "rs1", is.claims()),
		"RS256 on ec":    is.sign("RS256", "ec1", is.claims()),
		"lowercase alg":  relabel(is.sign("RS256", "rs1", is.claims()), "rs256"),
		"PS256 relabel":  relabel(is.sign("RS256", "rs1", is.claims()), "PS256"),
		"HS256 relabel":  relabel(is.sign("RS256", "rs1", is.claims()), "HS256"),
		"none relabel":   relabel(is.sign("RS256", "rs1", is.claims()), "none"),
		"ES384 relabel":  relabel(is.sign("ES256", "ec1", is.claims()), "ES384"),
		"two parts":      strings.Join(strings.Split(is.sign("RS256", "rs1", is.claims()), ".")[:2], "."),
		"unknown kid":    is.sign("ES256", "nope", is.claims()),
		"oversize token": strings.Repeat("a", maxTokenBytes+1),
	} {
		if _, err := v.Verify(t.Context(), tok); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: %v, want ErrInvalidToken", name, err)
		}
	}
}

// relabel changes only the header's alg and keeps the old signature.
func relabel(tok, alg string) string {
	parts := strings.Split(tok, ".")
	h, _ := b64.DecodeString(parts[0])
	var m map[string]string
	_ = json.Unmarshal(h, &m)
	m["alg"] = alg
	nh, _ := json.Marshal(m)
	return b64.EncodeToString(nh) + "." + parts[1] + "." + parts[2]
}

// An unknown kid refetches the key set at most once a minute; a key published later is then accepted.
func TestActorVerifierUnknownKidRefetch(t *testing.T) {
	is := newIssuer(t)
	now := t0
	v := newTestVerifier(t, is, &now)
	ec2, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	is.mu.Lock()
	is.keys = append(is.keys, map[string]string{"kty": "EC", "kid": "ec2", "use": "sig", "alg": "ES256", "crv": "P-256",
		"x": b64.EncodeToString(ec2.X.FillBytes(make([]byte, 32))), "y": b64.EncodeToString(ec2.Y.FillBytes(make([]byte, 32)))})
	is.mu.Unlock()
	is.ec = ec2
	tok := is.sign("ES256", "ec2", is.claims())
	start := is.jwksHits.Load()
	if _, err := v.Verify(t.Context(), tok); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("new kid within a minute of the last fetch: %v", err)
	}
	if _, err := v.Verify(t.Context(), is.sign("ES256", "zzz", is.claims())); !errors.Is(err, ErrInvalidToken) || is.jwksHits.Load() != start {
		t.Fatalf("unknown kids must not refetch within a minute: %v, %d fetches", err, is.jwksHits.Load()-start)
	}
	now = now.Add(refetchEvery)
	if _, err := v.Verify(t.Context(), tok); err != nil || is.jwksHits.Load() != start+1 {
		t.Fatalf("after a minute: %v, %d fetches", err, is.jwksHits.Load()-start)
	}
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
	} {
		if _, err := NewActorVerifier(t.Context(), iss, is.srv.Client(), nil); err == nil {
			t.Errorf("%s: accepted issuer %q", name, iss)
		}
	}
	is.docIssuer = "https://other.example"
	if _, err := NewActorVerifier(t.Context(), is.srv.URL, is.srv.Client(), nil); err == nil {
		t.Error("discovery document naming another issuer accepted")
	}
	is.docIssuer = ""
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
