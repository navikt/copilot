package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/navikt/copilot/fleet-control/internal/model"
	"github.com/navikt/copilot/fleet-control/internal/store"
)

// Write API (#2625, #2626). A team member submits a draft version, a second
// member of the same team approves the exact content (by hash), and approval
// publishes it. Any one member can revoke or roll back to the previously
// published version: stopping takes one person, starting takes two.

// validateServer applies model.ValidateRoute and the registry rules to hostile input and returns
// the server it describes. The route path is always /mcp/<namespace>/<name>, so a team can only
// claim routes in its own namespace.
func validateServer(cluster, ns, name string, route *model.Route, registry json.RawMessage) (model.Server, error) {
	s := model.Server{Namespace: ns, Name: name}
	if route == nil && len(registry) == 0 {
		return s, errors.New("registry or route is required")
	}
	if route != nil {
		route.Path = "/mcp/" + ns + "/" + name
		if err := model.ValidateRoute(cluster, *route); err != nil {
			return s, err
		}
		s.Route = route
	}
	if len(registry) > 0 {
		// mcp-registry rejects the whole snapshot without these.
		// shortcut: only the required fields; a validator shared with
		// mcp-registry is the full fix (#2690).
		var req struct {
			Description any `json:"description"`
			Version     any `json:"version"`
		}
		_ = json.Unmarshal(registry, &req)
		desc, _ := req.Description.(string)
		ver, _ := req.Version.(string)
		if strings.TrimSpace(desc) == "" || len(desc) > 100 || strings.TrimSpace(ver) == "" {
			return s, errors.New("registry: description (1 to 100 characters) and version are required strings")
		}
		if err := validateRegistryExtras(registry); err != nil {
			return s, fmt.Errorf("registry: %w", err)
		}
		e, err := parseRegistryEntry(registry)
		if err != nil {
			return s, fmt.Errorf("registry: %w", err)
		}
		// Without a gateway remote the parser defaults the namespace to
		// copilot; the owning namespace is then the authenticated path's.
		if e.GatewayPath == "" {
			e.Namespace = ns
		}
		if e.Namespace != ns || e.Name != name {
			return s, fmt.Errorf("registry: entry %q maps to %s, not %s", e.RegistryName, e.Key(), s.Key())
		}
		// A registry entry joins a route only through a gateway remote pointing to it.
		if (s.Route == nil) != (e.GatewayPath == "") {
			return s, errors.New("registry: a gateway remote needs a route, and a route needs a gateway remote")
		}
		s.RegistryName, s.Registry = e.RegistryName, e.Registry
	}
	return s, nil
}

var tagRegex = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// validateRegistryExtras applies mcp-registry's tag and title rules (validation.go) to what teams
// now edit in /fleet (#3330). fleet-control cannot import that module, so this is its own copy.
func validateRegistryExtras(raw json.RawMessage) error {
	var e struct {
		Title any `json:"title"`
		Tags  any `json:"tags"`
		Repo  *struct {
			Source string `json:"source"`
		} `json:"repository"`
	}
	_ = json.Unmarshal(raw, &e)
	if t, ok := e.Title.(string); (e.Title != nil && !ok) || len(t) > 100 {
		return errors.New("title is a string of at most 100 characters")
	}
	// mcp-registry rejects the whole snapshot for a repository without source, and repository publishes without approval.
	if e.Repo != nil && strings.TrimSpace(e.Repo.Source) == "" {
		return errors.New("repository.source is required")
	}
	if e.Tags == nil {
		return nil
	}
	tags, ok := e.Tags.([]any)
	if !ok || len(tags) > 10 {
		return errors.New("tags is a list of at most 10 kebab-case tags")
	}
	seen := map[string]bool{}
	for _, v := range tags {
		t, ok := v.(string)
		if !ok || !tagRegex.MatchString(t) || seen[t] {
			return errors.New("each tag is unique, lowercase kebab-case")
		}
		seen[t] = true
	}
	return nil
}

// apiError is a refusal the caller can act on; any other error is a 503.
type apiError struct {
	code   int
	reason string
	msg    string
}

func (e *apiError) Error() string { return e.msg }

func refuse(code int, reason, format string, args ...any) error {
	return &apiError{code, reason, fmt.Sprintf(format, args...)}
}

// lockRoutes takes the routes snapshot lock and returns the servers as they
// are before the write. The lock serialises approvals and rollbacks, so two
// writes that each fit cannot together exceed the limit.
// The lock is only correct under READ COMMITTED: each statement after it must
// see rows that writers holding the lock before us have committed.
func lockRoutes(ctx context.Context, tx pgx.Tx, cluster string) ([]model.Server, error) {
	if cluster == "" {
		return nil, errors.New("NAIS_CLUSTER_NAME is not set; route targets need a cluster")
	}
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", store.SnapshotLockKey("routes")); err != nil {
		return nil, err
	}
	return store.QueryServers(ctx, tx, cluster)
}

// checkRoutesFit runs routesFit on what tx would publish, against before
// from lockRoutes.
func checkRoutesFit(ctx context.Context, tx pgx.Tx, cluster, ns string, before []model.Server) error {
	servers, err := store.QueryServers(ctx, tx, cluster)
	if err != nil {
		return err
	}
	if routesFitPause != nil {
		routesFitPause()
	}
	return routesFit(before, servers, ns)
}

// routesFitPause lets a test widen the window between read and commit.
var routesFitPause func()

// decodeBody reads one JSON object of at most 1 MiB with no unknown fields.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		return stErr(http.StatusRequestEntityTooLarge, ReasonRequestTooLarge, "request body exceeds 1 MiB")
	}
	if err != nil {
		return refuse(http.StatusBadRequest, ReasonBadRequest, "invalid body: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return refuse(http.StatusBadRequest, ReasonBadRequest, "invalid body: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return refuse(http.StatusBadRequest, ReasonBadRequest, "invalid body: trailing content")
	}
	return nil
}
