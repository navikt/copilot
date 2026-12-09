package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

const (
	applySetsPath = "/apis/fleet.nav.no/v1alpha1/applysets"
	maxBodyBytes  = 256 << 10
	coreTimeout   = 30 * time.Second
	// maxCoreBytes bounds a core response (agreed 1 MiB). An ApplySet answer
	// lists results for at most 256 KiB of input, so this leaves ample room.
	maxCoreBytes = 1 << 20
	// maxBodyReaders caps body reads in flight, which start only after the token and owner check: 64 x 256 KiB
	// is 16 MiB worst case, well under the pod's 128 MiB.
	maxBodyReaders = 64
)

type tokenSource func(ctx context.Context) (string, error)

type server struct {
	audience  string
	ownerIDs  []string
	coreURL   string // fleet-control base URL, no trailing slash
	jwks      *jwks
	appToken  tokenSource
	core      *http.Client
	bodySlots chan struct{} // capacity maxBodyReaders
	perIP     *limiter
	global    *limiter
	perRepo   *limiter
	requests  *prometheus.CounterVec
	xffHops   prometheus.Observer
	now       func() time.Time
	log       *slog.Logger
}

type outcome struct {
	verdict, reason string
	c               *claims
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := s.now()
	reqID := newRequestID()
	// Set before handle so every answer carries it: own rejections and forwarded core answers alike.
	w.Header().Set("X-Request-Id", reqID)
	o := s.handle(w, r, reqID)
	s.requests.WithLabelValues(o.verdict, o.reason).Inc()
	attrs := []any{"request_id", reqID, "verdict", o.verdict, "reason", o.reason, "latency_ms", s.now().Sub(start).Milliseconds()}
	// No value from the token: fleet-control's audit row has repository, run and sha under the same request_id.
	s.log.Info("request", attrs...)
}

// handle runs the checks of contract §2 in order. Each returns early and fails closed.
func (s *server) handle(w http.ResponseWriter, r *http.Request, reqID string) outcome {
	// 1. Per-IP limit before anything else.
	ip, hops := s.clientIP(r)
	s.xffHops.Observe(float64(hops))
	if ok, saturated, retry := s.perIP.allowSat(ip); !ok {
		writeStatus(w, http.StatusTooManyRequests, "TooManyRequests", "rate limit", retry)
		if saturated {
			return outcome{"rejected", "ip_limit_saturated", nil}
		}
		return outcome{"rejected", "ip_limit", nil}
	}

	// 2. Method, path, content type, size.
	if r.Method != http.MethodPost || r.URL.Path != applySetsPath {
		w.WriteHeader(http.StatusNotFound)
		return outcome{"rejected", "not_found", nil}
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeStatus(w, http.StatusUnsupportedMediaType, "UnsupportedMediaType", "Content-Type must be application/json", 0)
		return outcome{"rejected", "content_type", nil}
	}
	if r.ContentLength > maxBodyBytes {
		writeStatus(w, http.StatusRequestEntityTooLarge, "RequestEntityTooLarge", "body over 256 KiB", 0)
		return outcome{"rejected", "too_large", nil}
	}
	// 3-4. JWT signature and claims, before any body byte is read: without a valid token from an allowed
	// owner nobody can hold a body slot (M2). The token is in a header, bounded by ReadHeaderTimeout.
	token, ok := bearer(r)
	if !ok {
		writeUnauthorized(w)
		return outcome{"rejected", "no_token", nil}
	}
	c, err := verify(r.Context(), s.jwks, token, s.audience, s.now())
	if errors.Is(err, errJWKSUnavailable) {
		writeStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "token keys unavailable", 0)
		return outcome{"error", "jwks_unavailable", nil}
	}
	if err != nil {
		writeUnauthorized(w)
		return outcome{"rejected", "token_invalid", nil}
	}

	// 5. Owner allowlist; empty refuses all. repository_id keys the limit below.
	if c.RepositoryID == "" || c.RepositoryOwnerID == "" || !slices.Contains(s.ownerIDs, c.RepositoryOwnerID) {
		writeUnauthorized(w)
		return outcome{"rejected", "owner", c}
	}

	// Contract §2 check 1 and §4 answer a limit hit with 429 + Retry-After.
	select {
	case s.bodySlots <- struct{}{}:
	default:
		writeStatus(w, http.StatusTooManyRequests, "TooManyRequests", "rate limit", 1)
		return outcome{"rejected", "body_slots", c}
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	<-s.bodySlots
	if mbe := (*http.MaxBytesError)(nil); errors.As(err, &mbe) {
		writeStatus(w, http.StatusRequestEntityTooLarge, "RequestEntityTooLarge", "body over 256 KiB", 0)
		return outcome{"rejected", "too_large", c}
	}
	if err != nil {
		writeStatus(w, http.StatusBadRequest, "BadRequest", "could not read body", 0)
		return outcome{"rejected", "body_read", c}
	}

	if !json.Valid(body) {
		writeStatus(w, http.StatusBadRequest, "BadRequest", "body is not valid JSON", 0)
		return outcome{"rejected", "bad_json", c}
	}

	// 6. Global, then per repository.
	if ok, retry := s.global.allow("global"); !ok {
		writeStatus(w, http.StatusTooManyRequests, "TooManyRequests", "rate limit", retry)
		return outcome{"rejected", "global_limit", c}
	}
	if ok, retry := s.perRepo.allow(c.RepositoryID); !ok {
		writeStatus(w, http.StatusTooManyRequests, "TooManyRequests", "rate limit", retry)
		return outcome{"rejected", "repo_limit", c}
	}

	// 7. Event gate.
	if !eventAllowed(c) {
		writeStatus(w, http.StatusForbidden, "Forbidden", "event or ref not allowed", 0)
		return outcome{"rejected", "event", c}
	}

	return s.forward(w, r, reqID, token, body, c)
}

// forward sends the body unchanged to fleet-control, once. Only the headers set
// here reach the core, so no client X-Fleet-* header passes.
func (s *server) forward(w http.ResponseWriter, r *http.Request, reqID, ghToken string, body []byte, c *claims) outcome {
	ctx, cancel := context.WithTimeout(r.Context(), coreTimeout)
	defer cancel()
	appToken, err := s.appToken(ctx)
	if err != nil {
		writeStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "upstream unavailable", 0)
		return outcome{"error", "app_token", c}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.coreURL+applySetsPath, bytes.NewReader(body))
	if err != nil {
		writeStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "upstream unavailable", 0)
		return outcome{"error", "core_request", c}
	}
	// Contract §3: same query string, set verbatim on the fixed URL, never reparsed.
	req.URL.RawQuery = r.URL.RawQuery
	req.Header.Set("Content-Type", r.Header.Get("Content-Type"))
	req.Header.Set("Authorization", "Bearer "+appToken)
	req.Header.Set("X-Fleet-GitHub-Token", ghToken)
	req.Header.Set("X-Request-Id", reqID)
	resp, err := s.core.Do(req) //nolint:gosec // host is FLEET_CONTROL_URL from config; the client picks only the query
	if err != nil {
		writeStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "upstream unavailable", 0)
		return outcome{"error", "core_unavailable", c}
	}
	defer func() { _ = resp.Body.Close() }()

	// Read the whole answer before committing a status, so a core that fails
	// mid-body never yields a truncated 201.
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxCoreBytes+1))
	if err != nil || len(b) > maxCoreBytes {
		s.log.Error("core response unreadable", "request_id", reqID, "status", resp.StatusCode, "too_large", len(b) > maxCoreBytes)
		writeStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "upstream unavailable", 0)
		return outcome{"error", "core_body", c}
	}
	if resp.StatusCode >= 500 && !isStatus(b, resp.StatusCode) {
		writeStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "upstream unavailable", 0)
		return outcome{"error", "core_5xx", c}
	}
	copyCoreHeaders(w, resp)
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(b)
	if resp.StatusCode >= 500 {
		return outcome{"error", "core_5xx", c}
	}
	return outcome{"forwarded", "core_" + statusClass(resp.StatusCode), c}
}

func copyCoreHeaders(w http.ResponseWriter, resp *http.Response) {
	for _, h := range []string{"Content-Type", "Retry-After"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
}

// statusClass keeps the metric's reason label bounded.
func statusClass(code int) string {
	// Literal labels only: the code comes from the core's response.
	switch code {
	case 200:
		return "200"
	case 201:
		return "201"
	case 202:
		return "202"
	case 204:
		return "204"
	case 400:
		return "400"
	case 401:
		return "401"
	case 403:
		return "403"
	case 404:
		return "404"
	case 409:
		return "409"
	case 413:
		return "413"
	case 415:
		return "415"
	case 422:
		return "422"
	case 429:
		return "429"
	}
	switch {
	case code >= 200 && code < 300:
		return "2xx"
	case code >= 400 && code < 500:
		return "4xx"
	}
	return "other"
}

// isStatus reports whether b is a metav1.Status failure for HTTP status code.
func isStatus(b []byte, code int) bool {
	var st struct {
		APIVersion, Kind, Status string
		Code                     int
	}
	return json.Unmarshal(b, &st) == nil && st.APIVersion == "v1" && st.Kind == "Status" && st.Status == "Failure" && st.Code == code
}

func bearer(r *http.Request) (string, bool) {
	vals := r.Header.Values("Authorization")
	if len(vals) != 1 {
		return "", false
	}
	scheme, tok, ok := strings.Cut(vals[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || tok == "" || strings.ContainsAny(tok, " \t") {
		return "", false
	}
	return tok, true
}

// clientIP takes the rightmost X-Forwarded-For entry: the one the ingress
// appended. Entries to its left come from the client and are ignored. XFF is
// trusted only from a private-range peer (the in-cluster ingress); a public
// peer's own address is used. Other pods cannot be told apart from the ingress
// by address; Nais network policy keeps them out (fleet-ci has no inbound rules).
// It also returns the hop count, so the live chain can be checked in dev.
func (s *server) clientIP(r *http.Request) (string, int) {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		peer = r.RemoteAddr
	}
	pip := net.ParseIP(peer)
	vals := r.Header.Values("X-Forwarded-For")
	if len(vals) == 0 || pip == nil || (!pip.IsPrivate() && !pip.IsLoopback()) {
		return peer, 0
	}
	var chain []string
	for _, v := range vals {
		for p := range strings.SplitSeq(v, ",") {
			if ip := net.ParseIP(strings.TrimSpace(p)); ip != nil {
				chain = append(chain, ip.String())
			} else {
				chain = append(chain, "invalid")
			}
		}
	}
	if last := chain[len(chain)-1]; last != "invalid" {
		return last, len(chain)
	}
	return peer, len(chain)
}

type status struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Status     string `json:"status"`
	Code       int    `json:"code"`
	Reason     string `json:"reason"`
	Message    string `json:"message"`
}

func writeStatus(w http.ResponseWriter, code int, reason, msg string, retryAfter int) {
	w.Header().Set("Content-Type", "application/json")
	if retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	}
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(status{"v1", "Status", "Failure", code, reason, msg})
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
	writeStatus(w, http.StatusUnauthorized, "Unauthorized", "", 0)
}

func newRequestID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
