package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	// Enough to tell a metav1.Status from anything else on a core 5xx.
	maxCoreErrorBytes = 64 << 10
)

type tokenSource func(ctx context.Context) (string, error)

type server struct {
	audience string
	ownerIDs []string
	coreURL  string // fleet-control base URL, no trailing slash
	jwks     *jwks
	appToken tokenSource
	core     *http.Client
	perIP    *limiter
	global   *limiter
	perRepo  *limiter
	requests *prometheus.CounterVec
	now      func() time.Time
	log      *slog.Logger
}

type outcome struct {
	verdict, reason string
	c               *claims
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := s.now()
	reqID := newRequestID()
	o := s.handle(w, r, reqID)
	s.requests.WithLabelValues(o.verdict, o.reason).Inc()
	attrs := []any{"request_id", reqID, "verdict", o.verdict, "reason", o.reason, "latency_ms", s.now().Sub(start).Milliseconds()}
	if o.c != nil {
		attrs = append(attrs, "repository_id", o.c.RepositoryID, "run_id", o.c.RunID, "sha", o.c.SHA, "event_name", o.c.EventName)
	}
	s.log.Info("request", attrs...)
}

// handle runs the checks of contract §2 in order. Each returns early and fails closed.
func (s *server) handle(w http.ResponseWriter, r *http.Request, reqID string) outcome {
	// 1. Per-IP limit before anything else.
	if ok, retry := s.perIP.allow(clientIP(r)); !ok {
		writeStatus(w, http.StatusTooManyRequests, "TooManyRequests", "rate limit", retry)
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
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		writeStatus(w, http.StatusBadRequest, "BadRequest", "could not read body", 0)
		return outcome{"rejected", "body_read", nil}
	}
	if len(body) > maxBodyBytes {
		writeStatus(w, http.StatusRequestEntityTooLarge, "RequestEntityTooLarge", "body over 256 KiB", 0)
		return outcome{"rejected", "too_large", nil}
	}
	if !json.Valid(body) {
		writeStatus(w, http.StatusBadRequest, "BadRequest", "body is not valid JSON", 0)
		return outcome{"rejected", "bad_json", nil}
	}

	// 3-4. JWT signature and claims.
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

	// 5. Owner allowlist; empty refuses all.
	if c.RepositoryOwnerID == "" || !slices.Contains(s.ownerIDs, c.RepositoryOwnerID) {
		writeUnauthorized(w)
		return outcome{"rejected", "owner", c}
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
	target := s.coreURL + applySetsPath
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		writeStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "upstream unavailable", 0)
		return outcome{"error", "core_request", c}
	}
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

	if resp.StatusCode >= 500 {
		b, err := io.ReadAll(io.LimitReader(resp.Body, maxCoreErrorBytes+1))
		if err != nil || len(b) > maxCoreErrorBytes || !isStatus(b) {
			writeStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "upstream unavailable", 0)
			return outcome{"error", "core_5xx", c}
		}
		copyCoreHeaders(w, resp)
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(b)
		return outcome{"error", "core_" + strconv.Itoa(resp.StatusCode), c}
	}
	copyCoreHeaders(w, resp)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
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
	if code >= 200 && code < 300 {
		return strconv.Itoa(code)
	}
	switch code {
	case 400, 401, 403, 404, 409, 413, 415, 422, 429:
		return strconv.Itoa(code)
	}
	return fmt.Sprintf("%dxx", code/100)
}

func isStatus(b []byte) bool {
	var st struct{ APIVersion, Kind string }
	return json.Unmarshal(b, &st) == nil && st.APIVersion == "v1" && st.Kind == "Status"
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
// appended. Entries to its left come from the client and are ignored.
func clientIP(r *http.Request) string {
	if vals := r.Header.Values("X-Forwarded-For"); len(vals) > 0 {
		parts := strings.Split(vals[len(vals)-1], ",")
		if ip := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); ip != nil {
			return ip.String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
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
