package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/navikt/copilot/fleet-gateway-runtime/internal/mcpproxy"
	"github.com/navikt/copilot/lib/actorjwt"
)

// fleetGatewayAPI is the Texas target for the runtime's app token to fleet-gateway's agent ingress (dev only).
const fleetGatewayAPI = "api://" + devCluster + ".copilot.fleet-gateway/.default"

// maxMCPInFlight bounds open MCP calls and streams; each holds at most a 1 MiB request body and a 32 KiB buffer.
const maxMCPInFlight = 16

// newMCPProxy builds the proxy for FLEET_MCP_PROXY=on. Dev cluster only, and every missing or unsafe setting
// refuses startup: the MCP audience must be set and differ from the Vertex proxy's, so a token for one is never
// accepted by the other.
func newMCPProxy(ctx context.Context, getenv func(string) string, s seams) (*mcpproxy.Handler, error) {
	if c := getenv("NAIS_CLUSTER_NAME"); c != devCluster {
		return nil, fmt.Errorf("%s=on is allowed in %s only", mcpproxy.EnvSwitch, devCluster)
	}
	tokenURL := getenv("NAIS_TOKEN_ENDPOINT")
	if p, err := url.Parse(tokenURL); err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
		return nil, errors.New("NAIS_TOKEN_ENDPOINT must be an http(s) URL")
	}
	gateway := getenv("FLEET_GATEWAY_URL")
	if err := mcpproxy.ValidateGatewayURL(gateway); err != nil {
		return nil, err
	}
	issuer, aud := getenv("ACTOR_JWT_ISSUER"), getenv("ACTOR_JWT_MCP_AUDIENCE")
	if issuer == "" || strings.TrimSpace(aud) == "" || aud != strings.TrimSpace(aud) {
		return nil, errors.New("ACTOR_JWT_ISSUER and ACTOR_JWT_MCP_AUDIENCE are required, without surrounding spaces")
	}
	if aud == strings.TrimSpace(getenv("ACTOR_JWT_AUDIENCE")) {
		return nil, errors.New("ACTOR_JWT_MCP_AUDIENCE must differ from ACTOR_JWT_AUDIENCE")
	}
	ic := s.issuerClient
	if ic == nil {
		ic = s.client
	}
	ver, err := actorjwt.New(ctx, issuer, ic, nil)
	if err != nil {
		return nil, err
	}
	return mcpproxy.New(gateway, issuer, aud, mcpproxy.Deps{
		Verifier: ver,
		Authz:    &leaseAuthz{base: s.fleetControl, texas: tokenURL, client: s.client},
		Token:    func(ctx context.Context) (string, error) { return texasToken(ctx, s.client, tokenURL, fleetGatewayAPI) },
		Client:   mcpproxy.NewClient(nil),
	})
}
