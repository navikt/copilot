package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/navikt/copilot/fleet-gateway/internal/config"
)

// Fleet-Agent-Assertion (mcp-pilot-design part 12, F154): an ES256 JWT the gateway signs per agent call.
const (
	assertionTyp      = "fleet-agent+jwt"
	assertionLifetime = 60 * time.Second
	assertionTimeout  = 2 * time.Second
	kmsMetadataToken  = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token" //nolint:gosec // a URL, not a credential
	kmsBase           = "https://cloudkms.googleapis.com/v1/"
)

var kmsKeyVersion = regexp.MustCompile(`^projects/[a-z][a-z0-9-]{4,28}[a-z0-9]/locations/[a-z0-9-]+/keyRings/[A-Za-z0-9_-]+/cryptoKeys/[A-Za-z0-9_-]+/cryptoKeyVersions/[0-9]+$`)

// assertionKey signs a SHA-256 digest with an EC P-256 key and returns the 64-byte JOSE signature (r||s).
type assertionKey interface {
	Sign(ctx context.Context, digest []byte) ([]byte, error)
}

// assertionSigner signs with the first configured key and publishes all of them in the JWKS.
type assertionSigner struct {
	key  assertionKey
	pub  *ecdsa.PublicKey
	kid  string
	iss  string
	jwks []byte
}

type assertionClaims struct {
	Iss        string `json:"iss"`
	Aud        string `json:"aud"`
	Iat        int64  `json:"iat"`
	Nbf        int64  `json:"nbf"`
	Exp        int64  `json:"exp"`
	Jti        string `json:"jti"`
	Session    string `json:"session"`
	Run        string `json:"run"`
	Profile    string `json:"profile"`
	ProfileUID string `json:"profile_uid"`
	Principal  string `json:"principal"`
	Team       string `json:"team"`
	Tool       string `json:"tool,omitempty"`
	Ath        string `json:"ath"`
}

// newAssertionSigner signs with key, whose public key is pubs[0]; every key in pubs is published.
func newAssertionSigner(key assertionKey, pubs []*ecdsa.PublicKey, iss string) (*assertionSigner, error) {
	if key == nil || len(pubs) == 0 || iss == "" {
		return nil, errors.New("agent assertion needs a signing key and an issuer")
	}
	type jwk struct {
		Kty string `json:"kty"`
		Crv string `json:"crv"`
		X   string `json:"x"`
		Y   string `json:"y"`
		Kid string `json:"kid"`
		Alg string `json:"alg"`
		Use string `json:"use"`
	}
	keys := make([]jwk, 0, len(pubs))
	seen := map[string]bool{}
	for _, p := range pubs {
		if p == nil || p.Curve != elliptic.P256() {
			return nil, errors.New("agent assertion keys must be EC P-256")
		}
		raw, err := p.Bytes() // 0x04 || X || Y, each 32 bytes
		if err != nil {
			return nil, err
		}
		x, y := base64.RawURLEncoding.EncodeToString(raw[1:33]), base64.RawURLEncoding.EncodeToString(raw[33:])
		kid := thumbprint(x, y)
		if seen[kid] {
			return nil, errors.New("agent assertion key listed twice")
		}
		seen[kid] = true
		keys = append(keys, jwk{Kty: "EC", Crv: "P-256", X: x, Y: y, Kid: kid, Alg: "ES256", Use: "sig"})
	}
	jwks, err := json.Marshal(map[string]any{"keys": keys})
	if err != nil {
		return nil, err
	}
	return &assertionSigner{key: key, pub: pubs[0], kid: keys[0].Kid, iss: iss, jwks: jwks}, nil
}

// thumbprint is the RFC 7638 JWK thumbprint: required members in lexical order, no whitespace.
func thumbprint(x, y string) string {
	sum := sha256.Sum256([]byte(`{"crv":"P-256","kty":"EC","x":"` + x + `","y":"` + y + `"}`))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// sign returns the compact JWS for c. It checks the signature against the published key, so a KMS answer
// from another key never leaves the gateway.
func (s *assertionSigner) sign(ctx context.Context, c assertionClaims) (string, error) {
	h, err := json.Marshal(map[string]string{"alg": "ES256", "kid": s.kid, "typ": assertionTyp})
	if err != nil {
		return "", err
	}
	p, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	input := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(p)
	digest := sha256.Sum256([]byte(input))
	ctx, cancel := context.WithTimeout(ctx, assertionTimeout)
	defer cancel()
	sig, err := s.key.Sign(ctx, digest[:])
	if err != nil {
		return "", err
	}
	if len(sig) != 64 || !ecdsa.Verify(s.pub, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return "", errors.New("agent assertion: signature does not verify with the published key")
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// jwksHandler serves the public keys at /.well-known/jwks.json.
func (s *assertionSigner) jwksHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(s.jwks)
}

// assertionKeyNames parses AGENT_ASSERTION_KMS_KEYS: KMS key versions, the first signs.
func assertionKeyNames(v string) ([]string, error) {
	var names []string
	seen := map[string]bool{}
	for n := range strings.SplitSeq(v, ",") {
		n = strings.TrimSpace(n)
		if !kmsKeyVersion.MatchString(n) || seen[n] {
			return nil, errors.New("AGENT_ASSERTION_KMS_KEYS must list distinct Cloud KMS cryptoKeyVersions")
		}
		seen[n] = true
		names = append(names, n)
	}
	return names, nil
}

// kmsKey signs with a Cloud KMS EC_SIGN_P256_SHA256 key version over REST, as the pod's Workload Identity
// service account through the GKE metadata server. The private key never leaves KMS.
// shortcut: fetches a metadata token per call; cache it if KMS latency matters.
type kmsKey struct {
	name, base, tokenURL string
	client               *http.Client
}

func (k *kmsKey) Sign(ctx context.Context, digest []byte) ([]byte, error) {
	var out struct {
		Signature []byte `json:"signature"`
	}
	in, _ := json.Marshal(map[string]any{"digest": map[string][]byte{"sha256": digest}})
	if err := k.call(ctx, http.MethodPost, ":asymmetricSign", in, &out); err != nil {
		return nil, err
	}
	var rs struct{ R, S *big.Int }
	if rest, err := asn1.Unmarshal(out.Signature, &rs); err != nil || len(rest) != 0 || rs.R.Sign() <= 0 || rs.S.Sign() <= 0 || rs.R.BitLen() > 256 || rs.S.BitLen() > 256 {
		return nil, errors.New("kms sign: malformed signature")
	}
	return append(rs.R.FillBytes(make([]byte, 32)), rs.S.FillBytes(make([]byte, 32))...), nil
}

// publicKey reads the key version's public key and requires EC_SIGN_P256_SHA256.
func (k *kmsKey) publicKey(ctx context.Context) (*ecdsa.PublicKey, error) {
	var out struct {
		Pem       string `json:"pem"`
		Algorithm string `json:"algorithm"`
	}
	if err := k.call(ctx, http.MethodGet, "/publicKey", nil, &out); err != nil {
		return nil, err
	}
	b, _ := pem.Decode([]byte(out.Pem))
	if out.Algorithm != "EC_SIGN_P256_SHA256" || b == nil {
		return nil, fmt.Errorf("kms key %s is not EC_SIGN_P256_SHA256", k.name)
	}
	pub, err := x509.ParsePKIXPublicKey(b.Bytes)
	ec, ok := pub.(*ecdsa.PublicKey)
	if err != nil || !ok || ec.Curve != elliptic.P256() {
		return nil, fmt.Errorf("kms key %s is not EC P-256", k.name)
	}
	return ec, nil
}

// call sends one KMS request. Errors name only the status, never a body.
func (k *kmsKey) call(ctx context.Context, method, suffix string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.tokenURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := k.client.Do(req) //nolint:gosec // fixed metadata URL
	if err != nil {
		return errors.New("kms: metadata token request failed")
	}
	var mt struct {
		AccessToken string `json:"access_token"` //nolint:gosec // the pod's metadata token; never logged
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&mt)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || err != nil || mt.AccessToken == "" {
		return fmt.Errorf("kms: metadata token status %d", resp.StatusCode)
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err = http.NewRequestWithContext(ctx, method, k.base+k.name+suffix, rd)
	if err != nil {
		return errors.New("kms: bad request URL")
	}
	req.Header.Set("Authorization", "Bearer "+mt.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err = k.client.Do(req) //nolint:gosec // fixed KMS base and validated key name
	if err != nil {
		return errors.New("kms: request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return errors.New("kms: status " + strconv.Itoa(resp.StatusCode))
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(out); err != nil {
		return errors.New("kms: invalid response")
	}
	return nil
}

// assertionConfigErr checks what the agent upstream needs besides the keys.
func assertionConfigErr(cfg *Config) error {
	if _, err := assertionKeyNames(cfg.AgentAssertionKMSKeys); err != nil {
		return err
	}
	if err := config.ValidateHTTPURL(cfg.TexasExchangeEndpoint, false); err != nil {
		return fmt.Errorf("AGENT_ASSERTION_KMS_KEYS needs NAIS_TOKEN_EXCHANGE_ENDPOINT: %w", err)
	}
	return nil
}

// loadAssertionSigner reads the public key of every configured KMS key version; any failure stops startup.
func loadAssertionSigner(ctx context.Context, cfg *Config) (*assertionSigner, error) {
	names, err := assertionKeyNames(cfg.AgentAssertionKMSKeys)
	if err != nil {
		return nil, err
	}
	keys := make([]*kmsKey, len(names))
	pubs := make([]*ecdsa.PublicKey, len(names))
	for i, n := range names {
		keys[i] = &kmsKey{name: n, base: kmsBase, tokenURL: kmsMetadataToken, client: cfg.HTTPClient}
		if pubs[i], err = keys[i].publicKey(ctx); err != nil {
			return nil, err
		}
	}
	return newAssertionSigner(keys[0], pubs, cfg.BaseURL)
}
