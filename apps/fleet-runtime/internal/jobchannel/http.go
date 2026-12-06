package jobchannel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode"
)

const (
	basePath = "/runtime/v1/"
	// maxBody bounds what a server can make the worker read.
	maxBody = 1 << 20
	// claimPoll is the server's long-poll window; the client allows a bit more.
	claimPoll = 25 * time.Second
	// claimTimeout bounds one claim call, so a blackholed socket cannot hold it.
	claimTimeout = claimPoll + 5*time.Second
)

// HTTP is the Channel over HTTPS. TokenSource returns the Entra app bearer token
// for each request; how it is obtained is the caller's business.
type HTTP struct {
	base         string
	tokenSource  func(context.Context) (string, error)
	client       *http.Client
	claimTimeout time.Duration
}

// NewHTTP checks baseURL: https, or http only to a loopback IP (tests). Redirects
// are never followed, so the bearer token cannot be sent to another host.
func NewHTTP(baseURL string, tokenSource func(context.Context) (string, error), client *http.Client) (*HTTP, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" || strings.Contains(baseURL, "#") || u.User != nil || u.RawQuery != "" || u.ForceQuery {
		return nil, errors.New("invalid fleet-control base URL")
	}
	if u.Scheme != "https" {
		ip, perr := netip.ParseAddr(u.Hostname())
		if u.Scheme != "http" || perr != nil || !ip.IsLoopback() {
			return nil, errors.New("fleet-control base URL must be https")
		}
	}
	if tokenSource == nil {
		return nil, errors.New("token source required")
	}
	if client == nil {
		client = &http.Client{}
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &HTTP{base: u.JoinPath(basePath).String(), tokenSource: tokenSource, client: &c, claimTimeout: claimTimeout}, nil
}

// do sends one POST and returns the status and, for 200, the body.
func (h *HTTP) do(ctx context.Context, op string, in any) (int, []byte, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return 0, nil, err
	}
	tok, err := h.tokenSource(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("token: %w", err)
	}
	if tok == "" || strings.IndexFunc(tok, unicode.IsSpace) >= 0 {
		return 0, nil, errors.New("token source returned an unusable token")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.base+op, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := h.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusGone {
		return resp.StatusCode, nil, ErrGone
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
		return resp.StatusCode, nil, nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return 0, nil, err
	}
	if len(b) > maxBody {
		return 0, nil, errors.New("response too large")
	}
	return resp.StatusCode, b, nil
}

// Claim sends one claim request. The caller picks the token and reuses it when
// the outcome of an earlier try is unknown.
func (h *HTTP) Claim(ctx context.Context, claimToken string) (Lease, bool, error) {
	if !ValidClaimToken(claimToken) {
		return Lease{}, false, errors.New("invalid claim token")
	}
	ctx, cancel := context.WithTimeout(ctx, h.claimTimeout)
	defer cancel()
	code, b, err := h.do(ctx, "claim", map[string]string{"claim_token": claimToken})
	switch {
	case err != nil:
		return Lease{}, false, err
	case code == http.StatusNoContent:
		return Lease{}, false, nil
	case code != http.StatusOK:
		return Lease{}, false, &StatusError{code}
	}
	var l Lease
	if err := json.Unmarshal(b, &l); err != nil {
		return Lease{}, false, fmt.Errorf("decode lease: %w", err)
	}
	if err := CheckLease(l); err != nil {
		return Lease{}, false, err
	}
	return l, true, nil
}

// Heartbeat renews the lease. ctx bounds the call; the supervisor passes the time left.
func (h *HTTP) Heartbeat(ctx context.Context, leaseID string) (HeartbeatResponse, error) {
	if !leaseIDRE.MatchString(leaseID) {
		return HeartbeatResponse{}, errors.New("invalid lease id")
	}
	code, b, err := h.do(ctx, "heartbeat", map[string]string{"lease_id": leaseID})
	if err != nil {
		return HeartbeatResponse{}, err
	}
	if code != http.StatusOK {
		return HeartbeatResponse{}, &StatusError{code}
	}
	var r HeartbeatResponse
	if err := json.Unmarshal(b, &r); err != nil {
		return HeartbeatResponse{}, fmt.Errorf("decode heartbeat: %w", err)
	}
	return r, nil
}

// Complete reports success. message is a status summary, never job content.
func (h *HTTP) Complete(ctx context.Context, leaseID, code, message string) error {
	return h.finish(ctx, "complete", leaseID, code, message)
}

// Fail reports failure.
func (h *HTTP) Fail(ctx context.Context, leaseID, code, message string) error {
	return h.finish(ctx, "fail", leaseID, code, message)
}

func (h *HTTP) finish(ctx context.Context, op, leaseID, code, message string) error {
	if err := checkFinish(leaseID, code, message); err != nil {
		return err
	}
	in := map[string]string{"lease_id": leaseID, "code": code}
	if message != "" {
		in["message"] = message
	}
	status, _, err := h.do(ctx, op, in)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return &StatusError{status}
	}
	return nil
}
