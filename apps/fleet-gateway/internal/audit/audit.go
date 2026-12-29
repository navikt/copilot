// Package audit builds and emits fleet-gateway's audit log lines. The field
// names and nesting are a contract with log queries (README, runbook): change
// them only on purpose.
package audit

import (
	"context"
	"log/slog"
	"strconv"
	"strings"

	"github.com/navikt/copilot/fleet-gateway/internal/identity"
	"github.com/navikt/copilot/fleet-gateway/internal/metrics"
)

// Sanitize strips CR and LF so a value cannot forge a log line.
func Sanitize(s string) string {
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\r", "")
	return s
}

// MCP is one decision on an MCP route, logged as `audit mcp` in the OpenID
// AuthZEN Access Evaluation shape (owner decision 2026-11-18, #2342).
type MCP struct {
	Caller          identity.Caller // zero when the request had no valid session
	UserKey         string          // keyed hash of Caller.Subject, logged instead of the NAVident (#3681)
	Method, Tool    string
	Route, Backend  string // Route without the /mcp/ prefix
	RequestID       string
	HTTPMethod      string
	ScanIncomplete  bool
	HeaderMismatch  bool
	ProtocolVersion string // already capped and quoted by policy.ProtocolVersion
	HasMcpMethod    bool
	HasMcpName      bool
	Outcome         string
	DurationMS      int64
	Decision        string // "allow", "deny" or "" when stopped before the policy
	DecisionReason  string
	// Risk and RiskDecision are set on tools/call: the tool's risk and allow or would_deny (#2964).
	Risk, RiskDecision string
}

// LogMCP emits the `audit mcp` line.
func LogMCP(m MCP) {
	outcome := m.Outcome
	if status, ok := strings.CutPrefix(outcome, "upstream_"); ok {
		if code, err := strconv.Atoi(status); err == nil && code >= 100 && code <= 999 {
			outcome = "upstream_status"
		}
	}
	metrics.AuditEvents.WithLabelValues(outcome).Inc()
	// decision is true only when the gateway's own checks let the request through;
	// context.outcome tells what happened after that.
	reason := m.DecisionReason
	if m.Decision != "allow" && (m.Decision == "" || reason == "") {
		reason = m.Outcome
	}
	// agentgateway access-log names (owner decision 2026-11-24), flat dotted
	// keys emitted next to the AuthZEN fields. Same values, no new data.
	attrs := []any{
		"mcp.method.name", Sanitize(m.Method),
		"gen_ai.tool.name", Sanitize(m.Tool),
		"route", m.Route,
		"request.id", m.RequestID,
		"http.method", Sanitize(m.HTTPMethod),
	}
	// AuthZEN 1.0 §5.1 makes subject.id REQUIRED, so an unauthenticated
	// request has no subject rather than one with an empty id.
	// properties.client_id predates the actor group and stays for existing
	// queries; actor is who acted for the subject (#2582). No token is logged.
	if c := m.Caller; c.Subject != "" {
		attrs = append(attrs, "jwt.sub", m.UserKey)
		attrs = append(attrs, slog.Group("subject",
			"type", "user",
			"id", m.UserKey,
			slog.Group("properties",
				"client_id", Sanitize(c.Actor),
				slog.Group("actor", "type", c.ActorType, "id", Sanitize(c.Actor)),
				"issuer", c.Issuer,
				"assurance", c.Assurance,
			),
		))
	}
	slog.Info("audit mcp", append(attrs,
		slog.Group("action",
			"name", Sanitize(m.Method),
			slog.Group("properties", actionProps(m)...),
		),
		slog.Group("resource",
			"type", "mcp_route",
			"id", m.Route,
			slog.Group("properties", "backend", m.Backend),
		),
		slog.Group("context",
			"request_id", m.RequestID,
			"http_method", Sanitize(m.HTTPMethod),
			"scan_incomplete", m.ScanIncomplete,
			"header_mismatch", m.HeaderMismatch,
			"protocol_version", Sanitize(m.ProtocolVersion),
			slog.Group("mcp_headers",
				"method", m.HasMcpMethod,
				"name", m.HasMcpName,
			),
			"outcome", m.Outcome,
			"duration_ms", m.DurationMS,
		),
		// AuthZEN 1.0 §5.5: decision boolean plus optional context.
		slog.Group("decision",
			"decision", m.Decision == "allow",
			slog.Group("context", "reason", reason),
		),
	)...)
}

// Log uses the same outcome for metrics and the flat audit record. Callers must
// supply a fixed outcome; put request data only in the log attributes.
func Log(level slog.Level, message, outcome string, attrs ...any) {
	metrics.AuditEvents.WithLabelValues(outcome).Inc()
	slog.Log(context.Background(), level, message, append([]any{"outcome", outcome}, attrs...)...)
}

// LockoutEntry is one operator lock/undo action, stored as JSON in the audit
// outbox until it is logged.
type LockoutEntry struct {
	ID       string `json:"id"`
	Action   string `json:"action"`
	UserKey  string `json:"user_key"`
	Operator string `json:"operator"`
	At       int64  `json:"at"`
}

// LogLockout emits the `audit lockout` line for a drained outbox entry.
// Operator must already be a user key: every team can read the line (#3681).
func LogLockout(e LockoutEntry) {
	Log(slog.LevelInfo, "audit lockout", "ok",
		"id", e.ID,
		"action", e.Action,
		"user_key", e.UserKey,
		"operator", Sanitize(e.Operator),
		"at", e.At,
	)
}

// actionProps adds risk only on a risk-checked tools/call, so other records keep their shape.
func actionProps(m MCP) []any {
	props := []any{"tool", Sanitize(m.Tool)}
	if m.RiskDecision != "" {
		props = append(props, "risk", m.Risk, "risk_decision", m.RiskDecision)
	}
	return props
}
