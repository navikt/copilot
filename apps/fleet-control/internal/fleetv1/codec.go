package fleetv1

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// AEAD purposes (used as additional data) and the handle and cursor lifetime.
const (
	PurposeHandle = "fleet-v1-handle"
	PurposeCursor = "fleet-v1-cursor"
	HandleTTL     = 15 * time.Minute
)

var (
	errScope = &PublicError{Status: 409, Code: "action_scope_mismatch"}
	errStale = &PublicError{Status: 409, Code: "stale_precondition"}
	errCurs  = &PublicError{Status: 400, Code: "invalid_cursor"}
)

// Keys is an ordered AES-256 key set; the first key issues, any listed key verifies.
type Keys struct {
	ids  []string
	keys map[string][]byte
}

// NewKeys builds a key set; the first key issues, every key verifies.
func NewKeys(ids []string, keys [][]byte) (*Keys, error) {
	if len(ids) == 0 || len(ids) != len(keys) {
		return nil, errors.New("fleetv1: key set empty")
	}
	k := &Keys{ids: ids, keys: map[string][]byte{}}
	for i, id := range ids {
		if _, dup := k.keys[id]; dup || id == "" || strings.Contains(id, ".") || len(keys[i]) != 32 {
			return nil, errors.New("fleetv1: bad key")
		}
		k.keys[id] = keys[i]
	}
	return k, nil
}

// Claims is the sealed payload of a handle or cursor.
type Claims struct {
	V         int    `json:"v"`
	Kind      string `json:"kind"`
	Env       Env    `json:"env"`
	Team      string `json:"team"`
	Name      string `json:"name"`
	Op        string `json:"op"`
	Rev       string `json:"rev,omitempty"`
	Gen       string `json:"gen,omitempty"`
	Digest    string `json:"digest,omitempty"`
	FromGen   string `json:"fromGen,omitempty"`
	ServerRef string `json:"serverRef,omitempty"`
	Query     string `json:"q,omitempty"`
	After     string `json:"after,omitempty"`
	Sub       string `json:"sub"`
	Exp       int64  `json:"exp"`
}

// SubjectHash is the only form of the caller's person id inside a token.
func SubjectHash(oid string) string {
	h := sha256.Sum256([]byte(oid))
	return hex.EncodeToString(h[:])
}

func (k *Keys) gcm(id string) (cipher.AEAD, error) {
	key, ok := k.keys[id]
	if !ok {
		return nil, errors.New("unknown kid")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func (k *Keys) seal(purpose string, c Claims) (string, error) {
	if k == nil || len(k.ids) == 0 || !c.Env.valid() || c.Sub == "" || c.Exp == 0 {
		return "", errors.New("fleetv1: cannot issue")
	}
	c.V = 1
	g, err := k.gcm(k.ids[0])
	if err != nil {
		return "", err
	}
	pt, _ := json.Marshal(c)
	nonce := make([]byte, g.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return "", err
	}
	return k.ids[0] + "." + base64.RawURLEncoding.EncodeToString(g.Seal(nonce, nonce, pt, []byte(purpose))), nil
}

func (k *Keys) open(purpose, tok string) (Claims, bool) {
	var c Claims
	if k == nil {
		return c, false
	}
	id, body, ok := strings.Cut(tok, ".")
	if !ok {
		return c, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	g, gerr := k.gcm(id)
	if err != nil || gerr != nil || len(raw) < g.NonceSize() {
		return c, false
	}
	pt, err := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], []byte(purpose))
	if err != nil || json.Unmarshal(pt, &c) != nil || c.V != 1 || !c.Env.valid() {
		return c, false
	}
	return c, true
}

// IssueHandle seals a precondition or action handle for the caller sub.
func (k *Keys) IssueHandle(c Claims, now time.Time) (string, error) {
	c.Exp = now.Add(HandleTTL).Unix()
	return k.seal(PurposeHandle, c)
}

// Want is what the request itself says; every field must equal the handle's.
type Want struct {
	Kind, Team, Name, Op            string
	Env                             Env
	Gen, Digest, FromGen, ServerRef string
}

// VerifyHandle rejects before dispatch. Failures other than expiry are
// indistinguishable on purpose.
func (k *Keys) VerifyHandle(tok string, w Want, sub string, now time.Time) (Claims, error) {
	c, ok := k.open(PurposeHandle, tok)
	if !ok || c.Sub != sub || sub == "" {
		return Claims{}, errScope
	}
	if c.Kind != w.Kind || c.Env != w.Env || c.Team != w.Team || c.Name != w.Name || c.Op != w.Op ||
		c.Gen != w.Gen || c.Digest != w.Digest || c.FromGen != w.FromGen || c.ServerRef != w.ServerRef {
		return Claims{}, errScope
	}
	if now.Unix() >= c.Exp {
		return Claims{}, errStale
	}
	return c, nil
}

// IssueCursor binds a cursor to environment, kind, query, caller and position.
func (k *Keys) IssueCursor(env Env, kind, query, sub, after string, now time.Time) (string, error) {
	return k.seal(PurposeCursor, Claims{Kind: kind, Env: env, Query: query, Sub: sub, After: after, Exp: now.Add(HandleTTL).Unix()})
}

// OpenCursor returns the position after which the page continues.
func (k *Keys) OpenCursor(tok string, env Env, kind, query, sub string, now time.Time) (string, error) {
	c, ok := k.open(PurposeCursor, tok)
	if !ok || c.Env != env || c.Kind != kind || c.Query != query || c.Sub != sub || sub == "" || now.Unix() >= c.Exp {
		return "", errCurs
	}
	return c.After, nil
}
