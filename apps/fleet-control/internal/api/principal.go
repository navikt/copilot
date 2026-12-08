package api

// Principals of an AgentProfile (F154): who a job acts for.
const (
	PrincipalDelegated  = "Delegated"  // «På vegne av person»: a person's OBO token, the person is the brake
	PrincipalAutonomous = "Autonomous" // «På vegne av team»: an app token, the team answers for the job
)

// principalPolicy is the ceiling a profile type sets on its grants and jobs.
type principalPolicy struct {
	MaxMode     string // "read": jobs never write; "write": the grants decide
	AllowPR     bool   // the PR component may open a pull request for the job
	AllowMCP    bool   // the profile may grant MCP tools
	MaxRisk     string // highest grant maxRisk
	MaxAttempts int    // highest spec.maxAttempts; 0 leaves the job default
}

// principalDefaults is the one table of what each profile type may do (F155).
// Validation and the order path read it and nothing else, so lifting
// Autonomous to write with approval later is a change to this row.
var principalDefaults = map[string]principalPolicy{
	PrincipalDelegated: {MaxMode: "write", AllowPR: true, AllowMCP: true, MaxRisk: "Read"},
	// No MCP until agent identity is solved (Entra Agent ID or D-2b); no unattended retries.
	PrincipalAutonomous: {MaxMode: "read", AllowPR: false, AllowMCP: false, MaxRisk: "Read", MaxAttempts: 1},
}
