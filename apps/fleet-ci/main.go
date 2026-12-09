// fleet-ci is the public adapter between GitHub Actions and fleet-control's
// applysets route (navikt/copilot#3600).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func main() {
	level := slog.LevelInfo
	if strings.EqualFold(os.Getenv("LOG_LEVEL"), "debug") {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	if err := run(log); err != nil {
		log.Error("fleet-ci stopped", "error", err)
		os.Exit(1)
	}
}

const readTimeout = 20 * time.Second

func run(log *slog.Logger) error {
	s, err := newServer(os.Getenv, log, prometheus.DefaultRegisterer)
	if err != nil {
		return err
	}
	public := newPublicServer(s)
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	mux.HandleFunc("GET /health", ok)
	mux.HandleFunc("GET /ready", ok)
	mux.Handle("GET /metrics", promhttp.Handler())
	internal := &http.Server{Addr: ":8081", Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	errc := make(chan error, 2)
	go func() { errc <- public.ListenAndServe() }()
	go func() { errc <- internal.ListenAndServe() }()
	log.Info("fleet-ci listening", "public", public.Addr, "internal", internal.Addr)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, os.Interrupt)
	select {
	case err := <-errc:
		return err
	case <-stop:
	}
	ctx, cancel := context.WithTimeout(context.Background(), coreTimeout+5*time.Second)
	defer cancel()
	_ = internal.Shutdown(ctx)
	return public.Shutdown(ctx)
}

func newPublicServer(h http.Handler) *http.Server {
	return &http.Server{
		Addr:              ":8080",
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       readTimeout,
		// Budget: body read + JWKS fetch + Texas and core (one coreTimeout) +
		// margin, so fleet-ci always writes its 503 before the write deadline.
		WriteTimeout:   readTimeout + jwksFetchTimeout + coreTimeout + 5*time.Second,
		MaxHeaderBytes: 32 << 10,
		// OPTIONS * would otherwise skip the limiter and the 404.
		DisableGeneralOptionsHandler: true,
	}
}

// newServer reads config and refuses to start on anything missing.
func newServer(getenv func(string) string, log *slog.Logger, reg prometheus.Registerer) (*server, error) {
	get := func(k string) string { return strings.TrimSpace(getenv(k)) }
	aud, coreURL, coreAud, texas := get("FLEET_CI_AUDIENCE"), strings.TrimRight(get("FLEET_CONTROL_URL"), "/"), get("FLEET_CONTROL_AUDIENCE"), get("NAIS_TOKEN_ENDPOINT")
	if aud == "" || coreAud == "" {
		return nil, errors.New("FLEET_CI_AUDIENCE and FLEET_CONTROL_AUDIENCE are required")
	}
	for name, v := range map[string]string{"FLEET_CONTROL_URL": coreURL, "NAIS_TOKEN_ENDPOINT": texas} {
		if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("a valid %s is required", name)
		}
	}
	var owners []string
	for o := range strings.SplitSeq(get("FLEET_CI_OWNER_IDS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			owners = append(owners, o)
		}
	}
	if len(owners) == 0 {
		log.Warn("FLEET_CI_OWNER_IDS is empty: every request is refused")
	}
	requests := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "fleet_ci_requests_total",
		Help: "Requests to fleet-ci by verdict and reason.",
	}, []string{"verdict", "reason"})
	xffHops := prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "fleet_ci_xff_hops",
		Help:    "X-Forwarded-For entries per request from the ingress; verify before prod.",
		Buckets: []float64{0, 1, 2, 3, 4, 6},
	})
	for _, c := range []prometheus.Collector{requests, xffHops} {
		if err := reg.Register(c); err != nil {
			return nil, err
		}
	}
	now := time.Now
	texasClient := &http.Client{Timeout: 5 * time.Second, CheckRedirect: noRedirect}
	return &server{
		audience: aud,
		ownerIDs: owners,
		coreURL:  coreURL,
		jwks:     &jwks{url: githubJWKSURL, fetching: make(chan struct{}, 1), client: &http.Client{Timeout: 5 * time.Second, CheckRedirect: noRedirect}, now: now},
		appToken: texasToken(texasClient, texas, coreAud),
		// No retry anywhere: http.Client does not retry a POST with a body.
		core:      &http.Client{Timeout: coreTimeout, CheckRedirect: noRedirect},
		bodySlots: make(chan struct{}, maxBodyReaders),
		perIP:     newLimiter(120, 100_000, now),
		global:    newLimiter(600, 1, now),
		perRepo:   newLimiter(30, 100_000, now),
		requests:  requests,
		xffHops:   xffHops,
		now:       now,
		log:       log,
	}, nil
}

// texasToken gets fleet-ci's Entra app token for fleet-control. Texas caches it.
// noRedirect stops every outbound client from following a 3xx, so no token is sent to a redirect target.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func texasToken(client *http.Client, endpoint, target string) tokenSource {
	return func(ctx context.Context) (string, error) {
		payload, err := json.Marshal(map[string]string{"identity_provider": "entra_id", "target": target})
		if err != nil {
			return "", err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req) //nolint:gosec // endpoint validated at startup
		if err != nil {
			return "", err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("texas status %d", resp.StatusCode)
		}
		var out struct {
			AccessToken string `json:"access_token"` //nolint:gosec // decoded, never logged
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil || out.AccessToken == "" {
			return "", errors.New("invalid texas response")
		}
		return out.AccessToken, nil
	}
}
