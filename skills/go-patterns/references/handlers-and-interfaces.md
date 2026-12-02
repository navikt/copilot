# Handlers, Interfaces and Context

## Handler as Closure

A handler is a function that takes its dependencies and returns `http.HandlerFunc`. Tests pass a fake store; no global state.

```go
func handleGetResource(store Store, log *slog.Logger) http.HandlerFunc {
    return func(w http.ResponseWriter, r *http.Request) {
        id := r.PathValue("id")

        resource, err := store.GetResource(r.Context(), id)
        if err != nil {
            if errors.Is(err, ErrNotFound) {
                http.Error(w, "not found", http.StatusNotFound)
                return
            }
            log.Error("database error", "error", err, "id", id)
            http.Error(w, "internal error", http.StatusInternalServerError)
            return
        }

        w.Header().Set("Content-Type", "application/json")
        if err := json.NewEncoder(w).Encode(resource); err != nil {
            log.Error("encoding response", "error", err)
        }
    }
}
```

## Interfaces

```go
// ✅ Accept interfaces, return structs
type Store interface {
    GetResource(ctx context.Context, id string) (*Resource, error)
    SaveResource(ctx context.Context, r *Resource) error
}

func NewService(store Store, log *slog.Logger) *Service {
    return &Service{store: store, log: log}
}

// ✅ Small interfaces — one or two methods
type Validator interface {
    Validate(ctx context.Context) error
}

// ✅ Interface-based test doubles
type fakeStore struct {
    getResourceFn func(ctx context.Context, id string) (*Resource, error)
}

func (m *fakeStore) GetResource(ctx context.Context, id string) (*Resource, error) {
    return m.getResourceFn(ctx, id)
}
```

## Context Propagation

```go
// ✅ Always pass context through call chains
ctx := r.Context() // inherit from request
resource, err := service.Get(ctx, id)

// ✅ Use context for cancellation in goroutines
go func() {
    select {
    case <-ctx.Done():
        return
    case result := <-ch:
        process(result)
    }
}()
```
