// Package dolly is the HTTP client for dolly-fasade, called with an OBO token.
package dolly

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/navikt/copilot/lib/mcpkit"
)

// Per-request worst-case memory: body 1 MiB + ReadAll growth + json.Compact copy => ~4 MiB.
// With MaxConcurrentUpstream = 2 this stays far below GOMEMLIMIT 100 MiB.
const (
	MaxUpstreamBodyBytes  = 1 << 20 // 1 MiB
	MaxConcurrentUpstream = 2
	consumerID            = "mcp-dolly"
	DefaultPageSize       = 20
)

const maxProblemDetailRunes = 500

type upstreamStatusError struct {
	status int
	detail string
}

func (e *upstreamStatusError) Error() string {
	var msg string
	switch e.status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Sprintf("dolly-fasade denied access (status %d)", e.status)
	case http.StatusNotFound:
		msg = "not found in Dolly (status 404)"
	default:
		msg = fmt.Sprintf("dolly-fasade returned status %d", e.status)
	}
	if e.detail != "" {
		msg += ": " + e.detail
	}
	return msg
}

// problemDetail returns the capped, control-free detail of an application/problem+json 4xx body.
// 5xx bodies are never read: they relay downstream errors.
func problemDetail(resp *http.Response) string {
	if resp.StatusCode < 400 || resp.StatusCode >= 500 || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return ""
	}
	body, err := mcpkit.ReadLimited(resp.Body, 16<<10)
	if err != nil {
		return ""
	}
	var p struct {
		Detail string `json:"detail"`
	}
	if json.Unmarshal(body, &p) != nil {
		return ""
	}
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.TrimSpace(p.Detail))
	if r := []rune(clean); len(r) > maxProblemDetailRunes {
		clean = string(r[:maxProblemDetailRunes]) + "..."
	}
	return clean
}

// Client calls dolly-fasade. Callers bound concurrency; the client does not.
type Client struct {
	baseURL    string
	HTTPClient *http.Client
}

// NewClient returns a client for baseURL, which must already be validated.
func NewClient(baseURL string, httpClient *http.Client) *Client {
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), HTTPClient: httpClient}
}

// BestillingRequest is the body of POST /api/v1/dolly/bestilling/gruppe/{gruppeId}.
type BestillingRequest struct {
	Antall       int       `json:"antall"`
	Environments []string  `json:"environments"`
	Pdldata      PdlPerson `json:"pdldata"`
}

// PdlPerson is the PDL part of an order.
type PdlPerson struct {
	OpprettNyPerson OpprettNyPerson `json:"opprettNyPerson"`
	Person          *PersonDTO      `json:"person,omitempty"`
}

// OpprettNyPerson describes the persons Dolly creates.
type OpprettNyPerson struct {
	Identtype  string `json:"identtype"`
	Syntetisk  bool   `json:"syntetisk"`
	FoedtEtter string `json:"foedtEtter,omitempty"`
	FoedtFoer  string `json:"foedtFoer,omitempty"`
}

// PersonDTO holds optional person attributes.
type PersonDTO struct {
	Kjoenn []KjoennDTO `json:"kjoenn,omitempty"`
}

// KjoennDTO sets the gender of created persons.
type KjoennDTO struct {
	Kjoenn string `json:"kjoenn"`
}

// Get reads path from dolly-fasade and returns compacted JSON capped at MaxUpstreamBodyBytes.
func (c *Client) Get(ctx context.Context, token, path string, query url.Values) ([]byte, error) {
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	return c.doJSON(ctx, http.MethodGet, token, target, nil, false)
}

// CreateOrder is the order write call to Dolly: POST /api/v1/dolly/bestilling/gruppe/{gruppeId}.
// Dolly answers with the bare bestillingId; progress is read with GET /api/v1/dolly/bestilling/{id}.
// DELETE, fraidenter and importfrapdl must never be used.
// refund reports whether a failed call may safely return the reserved quota:
// only when the request provably did not reach Dolly or Dolly answered a 4xx.
func (c *Client) CreateOrder(ctx context.Context, token string, gruppeID int64, order BestillingRequest) (int64, bool, error) {
	payload, err := json.Marshal(order)
	if err != nil {
		return 0, true, fmt.Errorf("encode dolly order: %w", err)
	}
	target := fmt.Sprintf("%s/api/v1/dolly/bestilling/gruppe/%d", c.baseURL, gruppeID)
	var reqSent atomic.Bool
	traceCtx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteHeaders: func() { reqSent.Store(true) },
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				reqSent.Store(true)
			}
		},
	})
	body, err := c.doJSON(traceCtx, http.MethodPost, token, target, payload, false)
	if err == nil {
		id, perr := strconv.ParseInt(string(body), 10, 64)
		if perr != nil || id < 1 {
			return 0, false, fmt.Errorf("dolly-fasade returned no bestillingId; the order may have started")
		}
		return id, false, nil
	}
	if !reqSent.Load() {
		return 0, true, err
	}
	var statusErr *upstreamStatusError
	if errors.As(err, &statusErr) && statusErr.status >= http.StatusBadRequest && statusErr.status < http.StatusInternalServerError {
		return 0, true, err
	}
	return 0, false, err
}

// StopOrder stops a running order: PUT /api/v1/dolly/bestilling/{id}/stop. Dolly answers 200 without a body.
func (c *Client) StopOrder(ctx context.Context, token string, bestillingID int64) error {
	_, err := c.doJSON(ctx, http.MethodPut, token, fmt.Sprintf("%s/api/v1/dolly/bestilling/%d/stop", c.baseURL, bestillingID), nil, true)
	return err
}

// OrderGroupID returns the group an order belongs to, from the order status.
func (c *Client) OrderGroupID(ctx context.Context, token string, bestillingID int64) (int64, error) {
	body, err := c.Get(ctx, token, fmt.Sprintf("/api/v1/dolly/bestilling/%d", bestillingID), nil)
	if err != nil {
		return 0, err
	}
	var st struct {
		GruppeID int64 `json:"gruppeId"`
	}
	if err := json.Unmarshal(body, &st); err != nil || st.GruppeID < 1 {
		return 0, fmt.Errorf("dolly-fasade returned no group for the order")
	}
	return st.GruppeID, nil
}

func (c *Client) doJSON(ctx context.Context, method, token, target string, reqBody []byte, allowEmpty bool) ([]byte, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		bodyReader = bytes.NewReader(reqBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("build dolly request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json, application/problem+json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	callID, _ := ctx.Value(callIDKey{}).(string)
	if callID == "" {
		callID = randomCallID()
	}
	req.Header.Set("Nav-Call-Id", callID)
	req.Header.Set("Nav-Consumer-Id", consumerID)

	resp, err := c.HTTPClient.Do(req) //nolint:gosec // baseURL validated at startup, path built from validated integers
	if err != nil {
		return nil, fmt.Errorf("dolly-fasade request failed")
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &upstreamStatusError{status: resp.StatusCode, detail: problemDetail(resp)}
	}
	body, err := mcpkit.ReadLimited(resp.Body, MaxUpstreamBodyBytes)
	if err != nil {
		return nil, fmt.Errorf("dolly-fasade response exceeded %d bytes; use a smaller pageSize", MaxUpstreamBodyBytes)
	}
	if allowEmpty && len(bytes.TrimSpace(body)) == 0 {
		return nil, nil
	}
	var out bytes.Buffer
	if err := json.Compact(&out, body); err != nil {
		return nil, fmt.Errorf("invalid JSON from dolly-fasade")
	}
	return out.Bytes(), nil
}

// CurrentBrukerID returns the Dolly user id for the token's owner.
func (c *Client) CurrentBrukerID(ctx context.Context, token string) (string, error) {
	body, err := c.Get(ctx, token, "/api/v1/bruker/current", nil)
	if err != nil {
		return "", err
	}
	var b struct {
		BrukerID string `json:"brukerId"`
	}
	if err := json.Unmarshal(body, &b); err != nil || strings.TrimSpace(b.BrukerID) == "" {
		return "", fmt.Errorf("dolly-fasade returned no brukerId")
	}
	return b.BrukerID, nil
}

// GroupOwnerBrukerID fetches a group via the existing read path and returns opprettetAv.brukerId.
func (c *Client) GroupOwnerBrukerID(ctx context.Context, token string, gruppeID int64) (string, error) {
	path := fmt.Sprintf("/api/v1/gruppe/%d/page/0", gruppeID)
	body, err := c.Get(ctx, token, path, url.Values{"pageSize": {strconv.Itoa(DefaultPageSize)}})
	if err != nil {
		return "", err
	}
	var g struct {
		OpprettetAv struct {
			BrukerID string `json:"brukerId"`
		} `json:"opprettetAv"`
	}
	if err := json.Unmarshal(body, &g); err != nil || strings.TrimSpace(g.OpprettetAv.BrukerID) == "" {
		return "", fmt.Errorf("dolly-fasade returned no group owner")
	}
	return g.OpprettetAv.BrukerID, nil
}

type callIDKey struct{}

// WithCallID returns a ctx whose Dolly calls all send the returned Nav-Call-Id,
// so the audit log can carry an id we generated ourselves.
func WithCallID(ctx context.Context) (context.Context, string) {
	id := randomCallID()
	return context.WithValue(ctx, callIDKey{}, id), id
}

func randomCallID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
