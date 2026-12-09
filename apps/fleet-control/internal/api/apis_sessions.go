package api

import "time"

// Stage 1 limits (okter-design part 4 and 9). Constants until a profile field is needed.
const (
	sessionBudgetCents = 2500 // 25 USD per session
	runBudgetCents     = 500  // 5 USD per run (F150)
	sessionIdleTTL     = 7 * 24 * time.Hour
	sessionLifetime    = 30 * 24 * time.Hour
	// mcp.until = token exp minus this.
	tokenMargin = 2 * time.Minute
	// minTokenLife is the least a person's token must have left to be stored on a kjøring (part 6.3).
	minTokenLife = 10 * time.Minute
	// minRunDeadline and maxRunDeadline bound spec.runDeadline; the max is FLEET_RUNTIME_MAX_JOB_RUNTIME's ceiling.
	minRunDeadline = 5 * time.Minute
	maxRunDeadline = 24 * time.Hour
)

// causeTokenTooShort is mcp.reason for a kjøring whose person's token had under minTokenLife left.
const causeTokenTooShort = "TokenTooShort"

// AgentSessionSpec is locked after create: no PUT, no DELETE.
type AgentSessionSpec struct {
	AgentProfile SessionProfileRef `json:"agentProfile"`
	Execution    string            `json:"execution,omitempty"`
	Title        string            `json:"title,omitempty"`
	Message      *SessionMessage   `json:"message,omitempty"`
}

// SessionMessage is the text a person sends; attachments name artifacts (lane 2).
type SessionMessage struct {
	Text        string              `json:"text"`
	Attachments []MessageAttachment `json:"attachments,omitempty"`
}

// MessageAttachment names one artifact.
type MessageAttachment struct {
	Artifact string `json:"artifact"`
}

// SessionBudget is in USD as the API shows it; stored in cents.
type SessionBudget struct {
	LimitUSD float64 `json:"limitUSD"`
	UsedUSD  float64 `json:"usedUSD"`
}

// AgentSessionStatus is derived by fleet-control from stored runs and input requests, never from the harness.
type AgentSessionStatus struct {
	Conditions        []Condition   `json:"conditions"`
	ProfileGeneration int64         `json:"profileGeneration"`
	CreatedBy         *Actor        `json:"createdBy,omitempty"`
	Orderer           *Actor        `json:"orderer,omitempty"`
	CurrentRun        string        `json:"currentRun,omitempty"`
	Runs              int           `json:"runs"`
	LastEventID       string        `json:"lastEventID,omitempty"`
	Budget            SessionBudget `json:"budget"`
	IdleExpiresAt     time.Time     `json:"idleExpiresAt"`
	ExpiresAt         time.Time     `json:"expiresAt"`
	TraceID           string        `json:"traceID"`
	StoppedBy         *Actor        `json:"stoppedBy,omitempty"`
	// Purpose is set by fleet-control alone, Production at create; never read from the client.
	Purpose string `json:"purpose"`
}

// AgentSession is an agentøkt (part 1).
type AgentSession struct {
	APIVersion string             `json:"apiVersion"`
	Kind       string             `json:"kind"`
	Metadata   ObjectMeta         `json:"metadata"`
	Spec       AgentSessionSpec   `json:"spec"`
	Status     AgentSessionStatus `json:"status"`
}

// AgentRunSpec is set by fleet-control alone. A run is never retried.
type AgentRunSpec struct {
	Trigger           string    `json:"trigger"`
	InputRequest      string    `json:"inputRequest,omitempty"`
	ProfileGeneration int64     `json:"profileGeneration"`
	Deadline          time.Time `json:"deadline"`
}

// RunMcp keeps MCP expiry apart from the run deadline (part 14.15).
type RunMcp struct {
	Until  *time.Time `json:"until,omitempty"`
	Reason string     `json:"reason,omitempty"`
}

// AgentRunStatus is how a kjøring went.
type AgentRunStatus struct {
	Conditions    []Condition `json:"conditions"`
	StartedAt     *time.Time  `json:"startedAt,omitempty"`
	FinishedAt    *time.Time  `json:"finishedAt,omitempty"`
	Outcome       string      `json:"outcome,omitempty"`
	BudgetUsedUSD float64     `json:"budgetUsedUSD"`
	StoppedBy     *Actor      `json:"stoppedBy,omitempty"`
	Mcp           RunMcp      `json:"mcp"`
}

// AgentRun is a kjøring, created only by fleet-control.
type AgentRun struct {
	APIVersion string         `json:"apiVersion"`
	Kind       string         `json:"kind"`
	Metadata   ObjectMeta     `json:"metadata"`
	Spec       AgentRunSpec   `json:"spec"`
	Status     AgentRunStatus `json:"status"`
}

// Session conditions and reasons (part 2).
const (
	SessionRunning       = "Running"
	SessionInputRequired = "InputRequired"
	SessionIdle          = "Idle"
	SessionClosed        = "Closed"
)

// Run triggers and states (part 1, 2).
const (
	TriggerCreate   = "Create"
	TriggerMessage  = "Message"
	TriggerDecision = "Decision"

	RunQueued    = "Queued"
	RunRunning   = "Running"
	RunSucceeded = "Succeeded"
	RunFailed    = "Failed"
	RunKilled    = "Killed"
)

// sessionVisibility values on an Autonomous AgentProfile; default Team (F177).
const (
	VisibilityTeam         = "Team"
	VisibilityApproverOnly = "ApproverOnly"
)
