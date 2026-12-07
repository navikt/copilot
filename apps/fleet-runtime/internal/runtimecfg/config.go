// Package runtimecfg is the worker's copy of the transport config in
// apps/fleet-control/internal/runtimecfg. Separate Go modules cannot import each
// other's internal packages, and the two must stay equal: change both together.
// Model policy stays in fleet-control; the worker does not need it yet.
package runtimecfg

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// Config contains the worker's transport choices. The zero value is invalid.
type Config struct {
	ToolPath   string
	JobChannel string
}

// Parse rejects unset and reserved settings so a worker cannot fall back to another transport.
func Parse(toolPath, jobChannel string) (Config, error) {
	if toolPath != "ingress" {
		return Config{}, errors.New("TOOL_PATH must be ingress")
	}
	if jobChannel != "http" {
		return Config{}, errors.New("JOB_CHANNEL must be http")
	}
	return Config{ToolPath: toolPath, JobChannel: jobChannel}, nil
}

// Environment variables read by Load. All are set by the deployer; none is user or request input.
const (
	EnvEnabled   = "RUNTIME_ENABLED"
	EnvToolPath  = "TOOL_PATH"
	EnvChannel   = "JOB_CHANNEL"
	EnvWhitelist = "RUNTIME_INGRESS_WHITELIST"
)

// Load reads the runtime config. enabled is false only when RUNTIME_ENABLED is unset,
// empty or "false"; then nothing else is read. "true" requires a valid transport
// and a non-empty ingress whitelist. Any other RUNTIME_ENABLED value is an error.
func Load(getenv func(string) string) (cfg Config, whitelist []netip.Prefix, enabled bool, err error) {
	switch getenv(EnvEnabled) {
	case "", "false":
		return Config{}, nil, false, nil
	case "true":
	default:
		return Config{}, nil, false, fmt.Errorf("%s must be true or false", EnvEnabled)
	}
	if cfg, err = Parse(getenv(EnvToolPath), getenv(EnvChannel)); err != nil {
		return Config{}, nil, false, err
	}
	if whitelist, err = ParseWhitelist(getenv(EnvWhitelist)); err != nil {
		return Config{}, nil, false, err
	}
	return cfg, whitelist, true, nil
}

// mapped4 is the IPv4-mapped IPv6 range; any prefix touching it is rejected.
var mapped4 = netip.MustParsePrefix("::ffff:0:0/96")

// maxWhitelistEntries keeps many /8s from adding up to every address (256 of them do).
const maxWhitelistEntries = 32

// minBits is the shortest prefix accepted: broad enough for NAT ranges, too narrow
// for a catch-all, also when a catch-all is split into halves.
func minBits(p netip.Prefix) int {
	if p.Addr().Is4() {
		return 8
	}
	return 32
}

// ParseWhitelist parses a comma-separated CIDR list. Empty lists, empty entries,
// invalid CIDRs, IPv4-mapped IPv6, and prefixes shorter than /8 (IPv4) or /32
// (IPv6) are rejected, so the ingress is never open to everyone.
func ParseWhitelist(list string) ([]netip.Prefix, error) {
	entries := strings.Split(list, ",")
	if len(entries) > maxWhitelistEntries {
		return nil, fmt.Errorf("ingress whitelist has more than %d entries", maxWhitelistEntries)
	}
	var out []netip.Prefix
	for _, entry := range entries {
		p, err := netip.ParsePrefix(strings.Trim(entry, " "))
		if err != nil {
			return nil, fmt.Errorf("ingress whitelist entry %q: %w", entry, err)
		}
		if p.Overlaps(mapped4) || p.Bits() < minBits(p) {
			return nil, fmt.Errorf("ingress whitelist entry %q is too broad or IPv4-mapped", entry)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}
