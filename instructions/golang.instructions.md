---
description: "Go-regler for Nav-tjenester på Nais: plattformkrav (prober, logging, nedstenging, images) og bibliotekvalg som følger repoet."
applyTo: "**/*.go"
---

# Go on NAIS

Go-regler for Nav-tjenester på Nais-plattformen. Gjelder Go HTTP-tjenester, CLI-verktøy og plattformkomponenter.

> These rules apply when building Go services for the NAIS platform. For non-NAIS Go code (scripts, libraries), use standard Go conventions.

## Libraries

Follow the libraries the repo already uses (`go.mod`). Nav has no standard for database access, DI, test tools, config or HTTP router. For a new service, choose with the team. Do not add or swap a library beyond the task.

The Nav platform requirements below apply whatever libraries the repo uses.

## HTTP Server and Nais Probes

```go
func main() {
    log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

    mux := http.NewServeMux()

    // NAIS health endpoints
    mux.HandleFunc("GET /isalive", func(w http.ResponseWriter, _ *http.Request) {
        w.WriteHeader(http.StatusOK)
    })
    mux.HandleFunc("GET /isready", func(w http.ResponseWriter, _ *http.Request) {
        w.WriteHeader(http.StatusOK)
    })
    mux.HandleFunc("GET /metrics", promhttp.Handler().ServeHTTP)

    server := &http.Server{
        Addr:              ":8080",
        Handler:           mux,
        ReadHeaderTimeout: 10 * time.Second,
    }
    // start and shut down as in «Graceful Shutdown» below
}
```

- Every service exposes `/isalive`, `/isready` and `/metrics` (Prometheus).
- Always set `ReadHeaderTimeout` on `http.Server` (slowloris).

## Database

- Schema changes go through versioned SQL migrations. The migration tool is the repo's choice.
- Connection pool: keep max replicas (HPA max + rollout surge) × pool size < `max_connections`, with margin. Start low. Details: `database.instructions.md`.

## Structured Logging

```go
// ✅ JSON handler for production (NAIS log collection)
log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
    Level: slog.LevelInfo,
}))

// ❌ Don't use fmt.Printf or log.Println in production
```

- JSON to stdout. Use the structured logger the repo already uses; `log/slog` if there is none.
- Never log personal data (fødselsnummer, names, addresses) or tokens.

## Authentication

Service-to-service and on-behalf-of calls use Texas (TokenX, Entra ID, Maskinporten) as Nais injects it. Do not hand-roll token exchange. See `$tokenx-auth` and `$nav-auth`.

Validate inbound tokens through Texas (`NAIS_TOKEN_INTROSPECTION_ENDPOINT`). Fail closed: an invalid token gives 401, but a Texas error or timeout gives 5xx, never 401 and never a pass.

## Configuration and Secrets

- Read config and secrets from environment variables that Nais injects. A required variable that is missing stops startup (fail closed), it never falls back to a default.
- Never store secrets in code or config files.

## Graceful Shutdown

> **NAIS pod lifecycle:** When Kubernetes terminates a pod, the load balancer and pod are notified simultaneously. NAIS injects a `sleep 5` preStop hook before your app receives SIGTERM, so by the time SIGTERM arrives, the load balancer has already had 5+ seconds to drain traffic. Your app does **not** need to manipulate readiness probes during shutdown — just finish in-flight requests and exit. The default `terminationGracePeriodSeconds` (30s) gives you 25 seconds after SIGTERM.

```go
func main() {
    ctx, cancel := signal.NotifyContext(context.Background(),
        syscall.SIGINT, syscall.SIGTERM)
    defer cancel()

    server := &http.Server{Addr: ":8080", Handler: mux, ReadHeaderTimeout: 10 * time.Second}

    go func() {
        if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
            log.Error("server failed", "error", err)
            os.Exit(1)
        }
    }()

    <-ctx.Done()
    log.Info("shutting down")

    shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
    defer shutdownCancel()

    if err := server.Shutdown(shutdownCtx); err != nil {
        log.Error("shutdown failed", "error", err)
    }
}
```

Common anti-patterns:
- ❌ Setting readiness to `false` on SIGTERM — unnecessary on NAIS, the load balancer already stopped routing
- ❌ `terminationGracePeriodSeconds: 5` — too short, gives 0 seconds after SIGTERM
- ✅ `server.Shutdown()` drains in-flight requests — this is all you need

## Docker (Chainguard)

```dockerfile
FROM cgr.dev/chainguard/go:latest AS builder
ENV GOOS=linux CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -o /bin/app ./cmd/myservice

FROM cgr.dev/chainguard/static:latest
WORKDIR /app
COPY --from=builder /bin/app /app/app
ENTRYPOINT ["/app/app"]
```

`CGO_ENABLED=0` is required for the static Chainguard image.

## Go Patterns

Error handling, naming, interfaces, context, concurrency and tests: see the `$go-patterns` skill. If it is missing, install it with `nav-pilot install go-patterns` and follow standard Go conventions meanwhile.

## Boundaries

### ✅ Always
- JSON logs to stdout via a structured logger
- Wrap errors with `fmt.Errorf("context: %w", err)`
- Health endpoints (`/isalive`, `/isready`, `/metrics`)
- Graceful shutdown on SIGTERM with `server.Shutdown()`
- Chainguard base images for Docker
- Versioned SQL migrations for schema changes
- Preserve existing code structure when making targeted fixes — don't rename, restructure, or refactor working code beyond the task at hand

### ⚠️ Ask First
- Adding a library the repo does not already use (router, ORM, config, test tools)
- Non-PostgreSQL databases

### 🚫 Never
- `fmt.Println` or `log.Println` in production code
- Personal data or tokens in logs
- Full OS base images (Ubuntu, Alpine) in Docker
- Storing secrets in code or config files

## Related

| Resource | Use For |
|----------|---------|
| `$go-patterns` | Go idioms: errors, naming, interfaces, context, concurrency, tests |
| `$nais` | Nais manifest, GCP resources, accessPolicy |
| `$tokenx-auth` | TokenX and Texas |
| `$observability-setup` | Prometheus metrics, Grafana dashboards |
| `security-owasp` instruction | OWASP Top 10:2025 patterns for Go |
| `@security-champion-agent` | Threat modeling and security architecture |
