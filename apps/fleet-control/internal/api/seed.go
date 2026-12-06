package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/navikt/copilot/fleet-control/internal/model"
)

var (
	dnsLabelRegex   = model.DNSLabel
	toolNameRegex   = model.ToolName
	serverNameRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]*/[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
	// internalHostSuffixes are reachable only inside Nav; the registry is public.
	internalHostSuffixes = []string{".intern.nav.no", ".intern.dev.nav.no", ".nais.adeo.no", ".adeo.no", ".svc.cluster.local", ".internal", ".local", ".localhost"}
)

const (
	gatewayRemotePrefix = "https://fleet-gateway.{{domain_internal}}"
	internalTemplate    = "{{domain_internal}}"
)

// routesFile is the pilot-routes.<env>.yaml format read by fleet-gateway.
type routesFile struct {
	Version int `yaml:"version"`
	Routes  []struct {
		Route        string   `yaml:"route"`
		Team         string   `yaml:"team"`
		Target       string   `yaml:"target"`
		UpstreamURL  string   `yaml:"upstream_url"`
		Enabled      *bool    `yaml:"enabled"`
		Tools        []string `yaml:"tools"`
		PassAllTools bool     `yaml:"passAllTools"`
	} `yaml:"routes"`
}

// seedServers validates the route file before publishing any routes.
func seedServers(cluster string, routesYAML []byte) ([]model.Server, error) {
	routes, err := parseRoutes(cluster, routesYAML)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(routes))
	for i := range routes {
		s := &routes[i]
		if seen[s.Key()] {
			return nil, fmt.Errorf("duplicate route for %s", s.Key())
		}
		seen[s.Key()] = true
		s.Status = "published"
	}
	slices.SortFunc(routes, func(a, b model.Server) int { return strings.Compare(a.Key(), b.Key()) })
	return routes, nil
}

func parseRoutes(cluster string, raw []byte) ([]model.Server, error) {
	var doc routesFile
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("parse routes: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("routes file must contain a single YAML document")
	}
	if doc.Version != 2 {
		return nil, fmt.Errorf("unsupported routes version %d", doc.Version)
	}
	if len(doc.Routes) == 0 {
		return nil, errors.New("routes file has no routes")
	}
	out := make([]model.Server, 0, len(doc.Routes))
	for _, r := range doc.Routes {
		ns, name, err := splitRoutePath(r.Route)
		if err != nil {
			return nil, fmt.Errorf("route %q: %w", r.Route, err)
		}
		if r.PassAllTools {
			return nil, fmt.Errorf("route %q: passAllTools needs two approvals and cannot be seeded", r.Route)
		}
		if r.Team != ns {
			return nil, fmt.Errorf("route %q: team %q must equal namespace %q", r.Route, r.Team, ns)
		}
		if err := model.ValidateRoute(cluster, model.Route{Path: r.Route, Target: r.Target, UpstreamURL: r.UpstreamURL, Tools: r.Tools}); err != nil {
			return nil, fmt.Errorf("route %q: %w", r.Route, err)
		}
		out = append(out, model.Server{Namespace: ns, Name: name, Route: &model.Route{
			Path: r.Route, Target: r.Target, UpstreamURL: r.UpstreamURL,
			Enabled: r.Enabled == nil || *r.Enabled, Tools: r.Tools,
		}})
	}
	return out, nil
}

func parseRegistryEntry(raw json.RawMessage) (model.Server, error) {
	var entry map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&entry); err != nil {
		return model.Server{}, err
	}
	name, _ := entry["name"].(string)
	if len(name) < 3 || len(name) > 200 || !serverNameRegex.MatchString(name) {
		return model.Server{}, fmt.Errorf("invalid name %q", name)
	}
	if v, ok := entry["websiteUrl"].(string); ok {
		if err := validatePublicURL(v, false); err != nil {
			return model.Server{}, fmt.Errorf("%s: websiteUrl: %w", name, err)
		}
	}
	if repo, ok := entry["repository"].(map[string]any); ok {
		v, _ := repo["url"].(string)
		if err := validatePublicURL(v, false); err != nil {
			return model.Server{}, fmt.Errorf("%s: repository.url: %w", name, err)
		}
	}

	gatewayPath := ""
	ns, short := "copilot", strings.ToLower(name[strings.LastIndex(name, "/")+1:])
	if remotes, ok := entry["remotes"].([]any); ok {
		kept := remotes[:0]
		for _, r := range remotes {
			rm, _ := r.(map[string]any)
			u, _ := rm["url"].(string)
			if rest, ok := strings.CutPrefix(u, gatewayRemotePrefix); ok {
				var err error
				if gatewayPath != "" {
					return model.Server{}, fmt.Errorf("%s: more than one gateway remote", name)
				}
				if ns, short, err = splitRoutePath(rest); err != nil {
					return model.Server{}, fmt.Errorf("%s: gateway remote %q: %w", name, u, err)
				}
				gatewayPath = rest
				kept = append(kept, r)
				continue
			}
			if strings.Contains(u, internalTemplate) {
				slog.Info("registry drops an internal remote; only the gateway may be internal")
				continue
			}
			if err := validatePublicURL(u, true); err != nil {
				return model.Server{}, fmt.Errorf("%s: remote: %w", name, err)
			}
			kept = append(kept, r)
		}
		entry["remotes"] = kept
	}
	if !dnsLabelRegex.MatchString(short) {
		return model.Server{}, fmt.Errorf("%s: derived server name %q is not a DNS label", name, short)
	}
	body, err := json.Marshal(entry)
	if err != nil {
		return model.Server{}, err
	}
	return model.Server{Namespace: ns, Name: short, RegistryName: name, Registry: body, GatewayPath: gatewayPath}, nil
}

// validatePublicURL allows https on port 443 to a public DNS name, and plain
// http to loopback only when allowLoopback is set (local IDE MCP servers).
func validatePublicURL(raw string, allowLoopback bool) error {
	for i := 0; i < len(raw); i++ {
		if raw[i] <= ' ' || raw[i] > 126 || raw[i] == '{' {
			return errors.New("url must be printable ASCII without templates")
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.User != nil {
		return errors.New("userinfo is not allowed")
	}
	if strings.ContainsAny(u.Host, "%[]") && !allowLoopback {
		return errors.New("IP literals and zone IDs are not allowed")
	}
	host, err := normalizeHost(u.Hostname())
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		if allowLoopback && u.Scheme == "http" {
			return nil
		}
		return errors.New("loopback is only allowed as plain http in remotes")
	}
	if u.Scheme != "https" || (u.Port() != "" && u.Port() != "443") {
		return errors.New("must be https on port 443")
	}
	if strings.Contains(host, "xn--") || net.ParseIP(host) != nil || !strings.Contains(host, ".") || numericTLD(host) {
		return fmt.Errorf("host %q must be an ASCII DNS name", host)
	}
	for _, suffix := range internalHostSuffixes {
		if strings.HasSuffix("."+host, suffix) {
			return fmt.Errorf("host %q is internal", host)
		}
	}
	return nil
}

var (
	splitRoutePath = model.SplitRoutePath
	validateTools  = model.ValidateTools
	normalizeHost  = model.NormalizeHost
	numericTLD     = model.NumericTLD
)
