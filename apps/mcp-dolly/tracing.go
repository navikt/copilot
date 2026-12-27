package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.27.0"
	"go.opentelemetry.io/otel/trace"
)

// initTracer sets the W3C propagator unconditionally, so an inbound
// traceparent is continued and forwarded to Dolly even without an exporter.
// The exporter is set up only when Nais injects OTEL_EXPORTER_OTLP_ENDPOINT;
// the caller treats an error as "tracing off", never as fatal.
func initTracer(ctx context.Context, serviceName string) (func(context.Context) error, error) {
	otel.SetTextMapPropagator(propagation.TraceContext{})

	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		return func(context.Context) error { return nil }, nil
	}
	exporter, err := otlptracegrpc.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("create OTLP trace exporter: %w", err)
	}
	res, err := resource.New(ctx,
		resource.WithSchemaURL(semconv.SchemaURL),
		resource.WithAttributes(semconv.ServiceName(serviceName)),
		resource.WithFromEnv(),
	)
	if err != nil {
		return nil, fmt.Errorf("create OTel resource: %w", err)
	}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	otel.SetTracerProvider(tp)
	slog.Info("OTel tracer initialized", "service", serviceName)
	return tp.Shutdown, nil
}

// hideQuery wraps otelhttp's transport so spans never see the query string:
// otelhttp records the full URL in url.full, and dolly_search puts free text
// (names, possibly idents) there. The outer layer strips the query for
// otelhttp and the inner layer puts it back before the request is sent.
func hideQuery(next http.RoundTripper) http.RoundTripper {
	return queryStripper{otelhttp.NewTransport(queryRestorer{next})}
}

type fullURLKey struct{}

type queryStripper struct{ next http.RoundTripper }

func (q queryStripper) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.RawQuery == "" && !r.URL.ForceQuery {
		return q.next.RoundTrip(r)
	}
	r2 := r.Clone(context.WithValue(r.Context(), fullURLKey{}, r.URL))
	u := *r.URL
	u.RawQuery, u.ForceQuery = "", false
	r2.URL = &u
	return q.next.RoundTrip(r2)
}

type queryRestorer struct{ next http.RoundTripper }

func (q queryRestorer) RoundTrip(r *http.Request) (*http.Response, error) {
	if u, ok := r.Context().Value(fullURLKey{}).(*url.URL); ok {
		r = r.Clone(r.Context())
		r.URL = u
	}
	return q.next.RoundTrip(r)
}

// traceHTTP wraps h in otelhttp. Probes get no span. url.query is blanked and
// otelhttp does not record the Authorization header, so neither reaches a span.
func traceHTTP(h http.Handler) http.Handler {
	return otelhttp.NewHandler(h, "http",
		otelhttp.WithFilter(func(r *http.Request) bool {
			return r.URL.Path != "/health" && r.URL.Path != "/ready"
		}),
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
			return r.Method + " " + r.URL.Path
		}),
		// otelhttp v0.73.0 and later record url.query; the last value set wins.
		otelhttp.WithSpanOptions(trace.WithAttributes(semconv.URLQuery(""))),
	)
}

// traceID is the W3C trace id of ctx, empty when there is no trace.
func traceID(ctx context.Context) string {
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		return sc.TraceID().String()
	}
	return ""
}
