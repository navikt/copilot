package policy

import (
	"fmt"
	"strings"
)

// Risk ranks a tool's effect: read < propose < write (#2964).
type Risk int

// Risk levels in rank order. The zero value is unset, so an agent Caller
// built without max_risk is below every tool and may call none (#3734).
const (
	RiskRead Risk = iota + 1
	RiskPropose
	RiskWrite
)

func (r Risk) String() string {
	switch r {
	case RiskRead:
		return "read"
	case RiskPropose:
		return "propose"
	case 0:
		return "unset"
	default:
		return "write"
	}
}

// ParseRisk maps a snapshot risk value to its rank. Unknown or empty is write,
// so a missing classification never ranks a tool lower than it may be.
func ParseRisk(s string) Risk {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "read":
		return RiskRead
	case "propose":
		return RiskPropose
	default:
		return RiskWrite
	}
}

// ToolRisk is the risk of tool on a route whose snapshot gave toolRisk.
func ToolRisk(toolRisk map[string]string, tool string) Risk {
	return ParseRisk(toolRisk[tool])
}

// Caller is who calls a tool. Only agent profiles are capped by MaxRisk.
// Profile, Session and Run name the agentøkt and kjøring its MCP sessions belong to.
type Caller struct {
	Agent   bool
	MaxRisk Risk
	Profile string
	Session string
	Run     string
}

// AgentComplete reports whether an agent caller names its run and max_risk.
// The gateway refuses an agent caller that does not (#3734).
func (c Caller) AgentComplete() bool {
	return c.MaxRisk >= RiskRead && c.MaxRisk <= RiskWrite && strings.TrimSpace(c.Profile) != "" && strings.TrimSpace(c.Session) != "" && strings.TrimSpace(c.Run) != ""
}

// SessionOwner is the MCP session owner for navIdent calling as c. An agent
// run gets its own owner, so it never shares a session with the person or
// another run (#3734). Quoting keeps distinct runs from colliding.
func (c Caller) SessionOwner(navIdent string) string {
	if !c.Agent {
		return navIdent
	}
	return fmt.Sprintf("%s\nagent %q %q %q", navIdent, c.Profile, c.Session, c.Run)
}

// Kind is the caller_kind metric label.
func (c Caller) Kind() string {
	if c.Agent {
		return "agent"
	}
	return "human"
}

// RiskAllowed reports whether c may call a tool of risk r.
func RiskAllowed(c Caller, r Risk) bool {
	return !c.Agent || r <= c.MaxRisk
}

// ConfidentialFor is ConfidentialWrite for caller c: for an agent an
// unclassified route counts as confidential (#3734).
func ConfidentialFor(c Caller, dataClass string, r Risk) bool {
	return ConfidentialWrite(dataClass, r) || (c.Agent && r == RiskWrite && dataClass == "")
}

// ConfidentialWrite identifies writes that no caller profile may permit.
func ConfidentialWrite(dataClass string, r Risk) bool {
	return r == RiskWrite && dataClass != "" && dataClass != "Aapen" && dataClass != "Intern"
}

// CheckRisk decides a tools/call by risk. decision is allow or would_deny;
// refuse is true when enforce is set or c is an agent: report mode never
// refuses a human, and never lets an agent through (#3734).
func CheckRisk(toolRisk map[string]string, tool, dataClass string, c Caller, enforce bool) (r Risk, decision string, refuse bool) {
	r = ToolRisk(toolRisk, tool)
	if !ConfidentialFor(c, dataClass, r) && RiskAllowed(c, r) {
		return r, "allow", false
	}
	return r, "would_deny", enforce || c.Agent
}
