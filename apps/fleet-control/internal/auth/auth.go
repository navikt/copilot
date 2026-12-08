// Package auth validates Entra tokens through Texas, and resolves team
// membership through the Nais Console API or a local-only static list.
package auth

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
	"regexp"
	"slices"
	"strings"
	"time"
)

// Callers allowed to read the internal API. Each is matched by its full Entra
// client id, read from config, never by a name.
const (
	CallerGateway  = "fleet-gateway"
	CallerRegistry = "mcp-registry"
	// CallerRuntimeGateway is the Vertex proxy in fleet-gateway-runtime. Dev only, and only on the lease lookup (#3369).
	CallerRuntimeGateway = "fleet-gateway-runtime"
)

// Authz is the M2M guard: a Texas-validated Entra app token whose azp maps
// to a caller allowed on the route.
type Authz struct {
	introspectURL string
	client        *http.Client
	callers       map[string]string // azp -> caller
	admins        map[string]struct{}
	runtimes      map[string]struct{} // FLEET_RUNTIME_CLIENT_IDS
	homeTenant    string              // Entra tenant id; person tokens from any other tid are refused
	audience      string              // AZURE_APP_CLIENT_ID: fleet-control's own client id, the only accepted aud
	issuer        string              // AZURE_OPENID_CONFIG_ISSUER: the only accepted iss
}

// NewAuthzFromEnv builds the guard from the Nais environment; a missing or
// invalid setting is an error, so startup is refused.
func NewAuthzFromEnv() (*Authz, error) {
	endpoint := os.Getenv("NAIS_TOKEN_INTROSPECTION_ENDPOINT")
	gw, err := ClientIDFromEnv("FLEET_GATEWAY_CLIENT_ID", "fleet-gateway")
	if err != nil {
		return nil, err
	}
	reg, err := ClientIDFromEnv("MCP_REGISTRY_CLIENT_ID", "mcp-registry")
	if err != nil {
		return nil, err
	}
	a, err := newAuthz(endpoint, gw, reg, strings.TrimSpace(os.Getenv("AZURE_APP_CLIENT_ID")), strings.TrimSpace(os.Getenv("AZURE_OPENID_CONFIG_ISSUER")))
	if a != nil {
		// Set by Nais when azure.application is enabled. Empty: every person token is refused.
		a.homeTenant = strings.TrimSpace(os.Getenv("AZURE_APP_TENANT_ID"))
	}
	return a, err
}

func newAuthz(endpoint, gatewayID, registryID, audience, issuer string) (*Authz, error) {
	if u, err := url.Parse(endpoint); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("NAIS_TOKEN_INTROSPECTION_ENDPOINT must be an http(s) URL")
	}
	if gatewayID == "" || registryID == "" {
		return nil, errors.New("FLEET_GATEWAY_CLIENT_ID and MCP_REGISTRY_CLIENT_ID must be set")
	}
	if gatewayID == registryID {
		return nil, errors.New("FLEET_GATEWAY_CLIENT_ID and MCP_REGISTRY_CLIENT_ID must differ")
	}
	if audience == "" || issuer == "" {
		return nil, errors.New("AZURE_APP_CLIENT_ID and AZURE_OPENID_CONFIG_ISSUER must be set")
	}
	return &Authz{
		audience:      audience,
		issuer:        issuer,
		introspectURL: endpoint,
		client:        &http.Client{Timeout: 5 * time.Second},
		callers:       map[string]string{gatewayID: CallerGateway, registryID: CallerRegistry},
	}, nil
}

var (
	// ErrUnauthorized means the token is missing, invalid or not accepted here.
	ErrUnauthorized = errors.New("invalid token")
	// ErrForbidden is a valid person token without the right group.
	ErrForbidden = errors.New("not in the operator group")
	errTexas     = errors.New("token validation unavailable")
)

// Require wraps h so only the listed callers reach it: 401 for a missing or
// invalid token, 403 for another caller, 503 when Texas fails.
func (a *Authz) Require(h http.HandlerFunc, allowed ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		caller, err := a.caller(r.Context(), r.Header.Get("Authorization"))
		switch {
		case errors.Is(err, ErrUnauthorized):
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		case err != nil:
			slog.Error("token introspection failed", "error", err)
			http.Error(w, "token validation unavailable", http.StatusServiceUnavailable)
			return
		}
		for _, c := range allowed {
			if c == caller {
				h(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, caller)))
				return
			}
		}
		http.Error(w, "forbidden", http.StatusForbidden)
	}
}

type callerKey struct{}

// CallerFrom returns the caller that Require admitted, or "" outside Require.
func CallerFrom(ctx context.Context) string {
	c, _ := ctx.Value(callerKey{}).(string)
	return c
}

// KnownClient reports whether azp is already an M2M caller, an admin client or a runtime client,
// so no other role may claim it.
func (a *Authz) KnownClient(azp string) bool {
	_, ok := a.callers[azp]
	_, admin := a.admins[azp]
	_, runtime := a.runtimes[azp]
	return ok || admin || runtime
}

// AddRuntimeClient records a FLEET_RUNTIME_CLIENT_IDS client, so KnownClient and Application see it.
func (a *Authz) AddRuntimeClient(id string) {
	if a.runtimes == nil {
		a.runtimes = map[string]struct{}{}
	}
	// Entra sends azp in lowercase; a configured id in another case must still be refused as an orderer.
	a.runtimes[strings.ToLower(id)] = struct{}{}
}

// Application returns azp and oid of a client-credentials token: an app ordering as itself (#3707).
// idtyp must be "app" exactly, tid our tenant, azp and oid lowercase UUIDs, and NAVident absent.
// A system client (gateway, registry, admin, runtime, fleet-control itself) is refused. Whether azp
// is an agent app that may order is the caller's check.
func (a *Authz) Application(claims *TokenClaims, adminClientID string) (azp, oid string, err error) {
	if claims.Idtyp != "app" || a.homeTenant == "" || claims.Tid != a.homeTenant || claims.NAVident != "" ||
		!uuidRe.MatchString(claims.Azp) || !uuidRe.MatchString(claims.Oid) || a.KnownClient(claims.Azp) || a.IsAdmin(adminClientID, claims.Azp) || claims.Azp == a.audience {
		return "", "", ErrUnauthorized
	}
	return claims.Azp, claims.Oid, nil
}

// WithRuntimeGateway adds the runtime gateway as an M2M caller. An empty id adds nothing.
// Outside a dev cluster any id is an error, so startup is refused rather than the caller silently admitted.
func (a *Authz) WithRuntimeGateway(id, cluster string) error {
	if id == "" {
		return nil
	}
	if !DevCluster(cluster) {
		return errors.New("fleet-gateway-runtime is a caller in dev clusters only")
	}
	if !uuidRe.MatchString(id) {
		return errors.New("fleet-gateway-runtime client id must be a lowercase UUID")
	}
	if a.KnownClient(id) {
		return errors.New("fleet-gateway-runtime client id must differ from the other callers and admin clients")
	}
	a.callers[id] = CallerRuntimeGateway
	return nil
}

// WithAdmins sets the admin clients before the guard starts serving requests.
func (a *Authz) WithAdmins(ids ...string) error {
	admins := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" {
			return errors.New("admin client id must not be empty")
		}
		if _, ok := a.callers[id]; ok {
			return errors.New("admin client id must differ from gateway and registry client ids")
		}
		if _, dup := admins[id]; dup {
			return errors.New("admin client ids must be distinct: the extra id equals the primary id")
		}
		admins[id] = struct{}{}
	}
	a.admins = admins
	return nil
}

// IsAdmin reports whether azp is an admin client. Without a primary id the admin routes are off, so nobody is.
func (a *Authz) IsAdmin(primary, azp string) bool {
	_, extra := a.admins[azp]
	return primary != "" && (azp == primary || extra)
}

// IsExtraAdmin reports whether azp is an extra (non-primary) admin client.
func (a *Authz) IsExtraAdmin(primary, azp string) bool {
	_, ok := a.admins[azp]
	return ok && azp != primary
}

// caller returns the caller name for a valid app token, "" for a valid app
// token from an unknown client.
func (a *Authz) caller(ctx context.Context, header string) (string, error) {
	claims, err := a.Introspect(ctx, header)
	if err != nil {
		return "", err
	}
	// Only app tokens: a user token on behalf of fleet-gateway also has its azp.
	if claims.Idtyp != "app" {
		return "", ErrUnauthorized
	}
	return a.callers[claims.Azp], nil
}

// TokenClaims are the Texas introspection claims fleet-control reads.
type TokenClaims struct {
	Active bool `json:"active"`
	// Aud and Iss are checked against config in Introspect, on top of Texas.
	Aud      json.RawMessage `json:"aud"`
	Iss      string          `json:"iss"`
	Idtyp    string          `json:"idtyp"`
	Azp      string          `json:"azp"`
	NAVident string          `json:"NAVident"`
	// Name is the person's display name. Shown in the UI only.
	Name  string `json:"name"`
	Email string `json:"preferred_username"`
	Tid   string `json:"tid"`
	// Oid is the Entra object id of a person. The two-person rule in
	// v1alpha1 compares it; /admin/v1 does not read it.
	Oid string `json:"oid"`
	// acct is an optional Entra claim: 0 member, 1 guest. Nais does not
	// document it, so it may be absent.
	Acct *json.Number `json:"acct"`
	// Groups holds the Entra group object ids Nais assigns to the app
	// (azure.application.claims.groups), direct members only. Only the
	// kill switch reads it.
	Groups []string `json:"groups"`
}

// guest reports whether claims may belong to a guest account; anything
// missing or unexpected counts as a guest. acct decides when present.
// Otherwise the token must come from the home tenant and preferred_username
// must not be a B2B guest UPN (#EXT#).
func (c *TokenClaims) guest(homeTenant string) bool {
	if c.Acct != nil {
		return c.Acct.String() != "0"
	}
	return homeTenant == "" || c.Tid != homeTenant || strings.Contains(strings.ToUpper(c.Email), "#EXT#")
}

var navIdentRegex = regexp.MustCompile(`^[A-Z][0-9]{6}$`)

// User returns the NAVident and normalised preferred_username of a valid token that the primary admin client obtained
// on behalf of a person (OBO). App tokens, extra admin clients and other clients are rejected.
func (a *Authz) User(ctx context.Context, header, adminClientID string) (ident, email string, err error) {
	claims, err := a.Introspect(ctx, header)
	if err != nil {
		return "", "", err
	}
	return a.checkUser(claims, adminClientID, false)
}

func (a *Authz) checkUser(claims *TokenClaims, adminClientID string, allowExtra bool) (ident, email string, err error) {
	clientOK := adminClientID != "" && claims.Azp == adminClientID
	if allowExtra {
		clientOK = a.IsAdmin(adminClientID, claims.Azp)
	}
	// Person routes: idtyp absent or "user", and no guest accounts.
	if (claims.Idtyp != "" && claims.Idtyp != "user") || claims.guest(a.homeTenant) || !clientOK || !navIdentRegex.MatchString(claims.NAVident) {
		return "", "", ErrUnauthorized
	}
	// Team membership is keyed on preferred_username; without it there is
	// nothing to look up, so refuse.
	email = normEmail(claims.Email)
	if email == "" {
		return "", "", ErrUnauthorized
	}
	return claims.NAVident, email, nil
}

// Orderer is user plus the Entra oid and the name claim, for /apis: a person token without a
// lowercase-UUID oid is refused like any invalid token. When delegated is set, it also passes a
// person's OBO token obtained by another app. azp is then that app's client
// id, and the handler must bind it to a published agent profile. Texas and
// Introspect have checked aud, so the app is one preauthorized in accessPolicy.inbound.
func (a *Authz) Orderer(ctx context.Context, header, adminClientID string, delegated bool) (ident, email, oid, azp, name string, err error) {
	claims, err := a.Introspect(ctx, header)
	if err != nil {
		return "", "", "", "", "", err
	}
	return a.OrdererClaims(claims, adminClientID, delegated)
}

// OrdererClaims is Orderer on claims already introspected.
func (a *Authz) OrdererClaims(claims *TokenClaims, adminClientID string, delegated bool) (ident, email, oid, azp, name string, err error) {
	if !uuidRe.MatchString(claims.Oid) {
		return "", "", "", "", "", ErrUnauthorized
	}
	client := adminClientID
	if delegated && adminClientID != "" && !a.IsAdmin(adminClientID, claims.Azp) && uuidRe.MatchString(claims.Azp) {
		client = claims.Azp
	}
	ident, email, err = a.checkUser(claims, client, true)
	return ident, email, claims.Oid, claims.Azp, strings.TrimSpace(claims.Name), err
}

// Operator returns the NAVident and oid of a person token that the primary
// admin client obtained by OBO and whose groups claim holds groupID. No
// Nais Console lookup: the kill switch must work while Console is down.
// A missing claim, an empty groupID or a group not listed is ErrForbidden.
func (a *Authz) Operator(ctx context.Context, header, adminClientID, groupID string) (ident, oid string, err error) {
	claims, err := a.Introspect(ctx, header)
	if err != nil {
		return "", "", err
	}
	if !uuidRe.MatchString(claims.Oid) {
		return "", "", ErrUnauthorized
	}
	if ident, _, err = a.checkUser(claims, adminClientID, false); err != nil {
		return "", "", err
	}
	if groupID == "" || !slices.Contains(claims.Groups, groupID) {
		return "", "", ErrForbidden
	}
	return ident, claims.Oid, nil
}

// Introspect validates the bearer token with Texas and returns its claims
// when active.
func (a *Authz) Introspect(ctx context.Context, header string) (*TokenClaims, error) {
	tok, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || tok == "" || len(header) > 16*1024 || strings.ContainsAny(tok, " \t\r\n") {
		return nil, ErrUnauthorized
	}
	body, _ := json.Marshal(map[string]string{"identity_provider": "entra_id", "token": tok})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.introspectURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errTexas, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req) //nolint:gosec // endpoint validated at startup
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errTexas, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d", errTexas, resp.StatusCode)
	}
	var claims TokenClaims
	const maxBody = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read: %v", errTexas, err)
	}
	if len(raw) > maxBody {
		return nil, fmt.Errorf("%w: response over %d bytes", errTexas, maxBody)
	}
	// Unmarshal, unlike a single Decode, rejects trailing content.
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, fmt.Errorf("%w: decode: %v", errTexas, err)
	}
	if !claims.Active || claims.Iss != a.issuer || !hasAudience(claims.Aud, a.audience) {
		return nil, ErrUnauthorized
	}
	return &claims, nil
}

// hasAudience accepts aud as a string or an array, as JWT allows.
func hasAudience(raw json.RawMessage, want string) bool {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return one == want
	}
	// A null element is not a string: refuse the whole claim.
	var many []*string
	if json.Unmarshal(raw, &many) != nil || slices.Contains(many, nil) {
		return false
	}
	return slices.ContainsFunc(many, func(a *string) bool { return *a == want })
}

// ClientIDFromEnv resolves app's Entra client id from AZURE_APP_PRE_AUTHORIZED_APPS,
// which Nais fills from accessPolicy.inbound, matched on
// "<NAIS_CLUSTER_NAME>:copilot:<app>". Not listed there: the explicit envVar.
// Unparseable JSON refuses startup rather than falling back.
func ClientIDFromEnv(envVar, app string) (string, error) {
	id, err := preAuthorizedClientID(os.Getenv("NAIS_CLUSTER_NAME") + ":copilot:" + app)
	if id != "" || err != nil {
		return id, err
	}
	return strings.TrimSpace(os.Getenv(envVar)), nil
}

// ExtraAdminClientIDsFromEnv resolves prod my-copilot, which may call the routes listed in api.prodCallerRoutes on
// behalf of users in dev. In a dev cluster it is an error when the client is missing: startup is refused.
func ExtraAdminClientIDsFromEnv(cluster string) ([]string, error) {
	if !DevCluster(cluster) {
		return nil, nil
	}
	const name = "prod-gcp:copilot:my-copilot"
	id, err := preAuthorizedClientID(name)
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, errors.New(name + " is missing from AZURE_APP_PRE_AUTHORIZED_APPS")
	}
	if !uuidRe.MatchString(id) {
		return nil, errors.New(name + " has a client id that is not a lowercase UUID")
	}
	return []string{id}, nil
}

func preAuthorizedClientID(name string) (string, error) {
	if raw := strings.TrimSpace(os.Getenv("AZURE_APP_PRE_AUTHORIZED_APPS")); raw != "" {
		var apps []struct {
			Name     string `json:"name"`
			ClientID string `json:"clientId"`
		}
		if err := json.Unmarshal([]byte(raw), &apps); err != nil {
			return "", fmt.Errorf("AZURE_APP_PRE_AUTHORIZED_APPS: %w", err)
		}
		found := ""
		for _, a := range apps {
			id := strings.TrimSpace(a.ClientID)
			if a.Name != name || id == "" {
				continue
			}
			if found != "" && found != id {
				return "", fmt.Errorf("AZURE_APP_PRE_AUTHORIZED_APPS: %s has more than one client id", name)
			}
			found = id
		}
		return found, nil
	}
	return "", nil
}

// ErrNotPreAuthorized means the app has no entry in AZURE_APP_PRE_AUTHORIZED_APPS.
var ErrNotPreAuthorized = errors.New("the app is not in AZURE_APP_PRE_AUTHORIZED_APPS")

// ResolveAppClientID looks up "<cluster>:<namespace>:<app>" in
// AZURE_APP_PRE_AUTHORIZED_APPS, which Nais fills from accessPolicy.inbound.
// It reads the variable on every call and has no fallback: unset, invalid
// JSON, two ids or an id that is not a lowercase UUID is an error, and no
// entry is ErrNotPreAuthorized.
func ResolveAppClientID(cluster, namespace, app string) (string, error) {
	raw := strings.TrimSpace(os.Getenv("AZURE_APP_PRE_AUTHORIZED_APPS"))
	if raw == "" {
		return "", errors.New("AZURE_APP_PRE_AUTHORIZED_APPS is not set")
	}
	var apps []struct {
		Name     string `json:"name"`
		ClientID string `json:"clientId"`
	}
	if err := json.Unmarshal([]byte(raw), &apps); err != nil {
		return "", fmt.Errorf("AZURE_APP_PRE_AUTHORIZED_APPS: %w", err)
	}
	name := cluster + ":" + namespace + ":" + app
	found := ""
	for _, a := range apps {
		if a.Name != name {
			continue
		}
		switch {
		case !uuidRe.MatchString(a.ClientID):
			return "", errors.New("AZURE_APP_PRE_AUTHORIZED_APPS: " + name + " has a client id that is not a lowercase UUID")
		case found != "" && found != a.ClientID:
			return "", errors.New("AZURE_APP_PRE_AUTHORIZED_APPS: " + name + " has more than one client id")
		}
		found = a.ClientID
	}
	if found == "" {
		return "", ErrNotPreAuthorized
	}
	return found, nil
}
