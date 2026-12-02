# Concurrency, Tests, Config and Layout

## Parallel Work

Run independent calls in parallel with a group that cancels the rest on the first error. Use the helper the repo already has; otherwise `sync.WaitGroup` plus a cancelable context. Every goroutine must stop when `ctx` is done.

## Table-Driven Tests

```go
func TestHandleGetResource(t *testing.T) {
    tests := []struct {
        name       string
        id         string
        wantStatus int
    }{
        {"valid id", "abc-123", http.StatusOK},
        {"not found", "nonexistent", http.StatusNotFound},
    }

    for _, tt := range tests {
        t.Run(tt.name, func(t *testing.T) {
            req := httptest.NewRequest("GET", "/api/v1/resources/"+tt.id, nil)
            req.SetPathValue("id", tt.id)
            rec := httptest.NewRecorder()
            handleGetResource(testStore, slog.Default()).ServeHTTP(rec, req)

            if rec.Code != tt.wantStatus {
                t.Errorf("got status %d, want %d", rec.Code, tt.wantStatus)
            }
        })
    }
}
```

Integration tests against a real database: use the tool the repo already uses, and skip them under `testing.Short()`.

## Config From the Environment

Nais injects config and secrets as environment variables. A missing required variable stops startup.

```go
type Config struct {
    Port        string
    DatabaseURL string
}

func LoadConfig() (Config, error) {
    dbURL := os.Getenv("DATABASE_URL")
    if dbURL == "" {
        return Config{}, errors.New("required env var DATABASE_URL not set")
    }
    port := os.Getenv("PORT")
    if port == "" {
        port = "8080" // non-secret default only
    }
    return Config{Port: port, DatabaseURL: dbURL}, nil
}
```

## Project Layout

```
├── cmd/<service>/main.go     # Entry point
├── internal/                 # Private application code
│   ├── api/                  # HTTP handlers
│   ├── config/               # Configuration loading
│   └── [domain]/             # Business logic
├── .nais/
│   ├── app.yaml              # NAIS manifest
│   ├── app-dev.yaml          # Dev overrides
│   └── app-prod.yaml         # Prod overrides
├── Dockerfile
└── go.mod
```

Keep the layout the repo already has.
