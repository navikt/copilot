# Errors and Naming

## Error Handling

```go
// ✅ Wrap errors with context
if err != nil {
    return fmt.Errorf("fetching resource %s: %w", id, err)
}

// ✅ Sentinel errors for business logic
var ErrNotFound = errors.New("resource not found")
var ErrForbidden = errors.New("access denied")

// ✅ Translate the driver's "no rows" error to your own sentinel at the store boundary
if errors.Is(err, store.ErrNoRows) { // the no-rows error of the driver the repo uses
    return ErrNotFound
}

// ✅ Custom error types for rich error info
type ValidationError struct {
    Field   string
    Message string
}

func (e ValidationError) Error() string {
    return fmt.Sprintf("validation: %s — %s", e.Field, e.Message)
}

// ✅ Use errors.As for type assertion
var valErr ValidationError
if errors.As(err, &valErr) {
    http.Error(w, valErr.Message, http.StatusBadRequest)
    return
}

// ❌ Don't use %v for wrapping — loses error chain
return fmt.Errorf("error: %v", err)
```

## Naming Conventions

```go
// ✅ MixedCaps for identifiers; acronyms ALL CAPS
type HTTPClient struct { ... }    // not HttpClient
type URLValidator struct { ... }  // not UrlValidator

// ✅ Package names: lowercase, single word, no underscores
package database   // not package db_utils
package handlers   // not package httpHandlers

// ✅ Short receiver names (1-2 chars)
func (s *Service) Process(ctx context.Context) error { ... }

// ❌ Avoid generic package names
package util    // what utilities?
package common  // be specific
```
