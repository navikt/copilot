package bigquery

import (
	"bytes"
	"context"
	"log"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// A login in another case must hit the same cache entry, not start a new scan.
// The client is nil, so a cache miss would panic.
func TestCachedUserMetricsKeyIgnoresCase(t *testing.T) {
	c := NewCachedBigQueryClient(nil, time.Minute)
	want := &UserMetricsSummary{}
	c.cache.Set("user_metrics_octocat_7", want)
	got, err := c.GetUserMetrics(context.Background(), "OctoCat", 7)
	if err != nil || got != want {
		t.Fatalf("GetUserMetrics(OctoCat) = %v, %v; want the cached octocat entry", got, err)
	}
}

func TestCachedUserMetricsDebugLogOmitsLogin(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	prevLogWriter := log.Writer()
	prevLogFlags := log.Flags()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() {
		slog.SetDefault(prev)
		log.SetOutput(prevLogWriter)
		log.SetFlags(prevLogFlags)
	})

	c := NewCachedBigQueryClient(nil, time.Minute)
	want := &UserMetricsSummary{}
	c.cache.Set("user_metrics_octocat_7", want)

	got, err := c.GetUserMetrics(t.Context(), "OctoCat", 7)
	if err != nil || got != want {
		t.Fatalf("GetUserMetrics(OctoCat) = %v, %v; want cached entry", got, err)
	}

	out := logs.String()
	if !strings.Contains(out, `"msg":"Cache hit"`) {
		t.Fatalf("expected debug cache-hit log, got %q", out)
	}
	if strings.Contains(strings.ToLower(out), "octocat") {
		t.Errorf("cache-hit debug log leaked GitHub login: %s", out)
	}
}
