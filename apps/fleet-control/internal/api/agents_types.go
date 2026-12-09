package api

import (
	"encoding/json"
	"time"
)

// TypedRef points at another resource, as targetRefs in Gateway API.
type TypedRef struct {
	Group     string `json:"group"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

func (r TypedRef) key() string { return r.Namespace + "/" + r.Name }

// AgentGrantV1 is the v1 wire form of AgentGrant.
type AgentGrantV1 struct {
	ServerRef    TypedRef `json:"serverRef"`
	AllowedTools []string `json:"allowedTools"`
	MaxRisk      string   `json:"maxRisk"`
}

// AgentQuotaV1 is the v1 wire form of AgentQuota.
type AgentQuotaV1 struct {
	MaxInFlight       int `json:"maxInFlight"`
	RequestsPerMinute int `json:"requestsPerMinute"`
	DailyCallsPerUser int `json:"dailyCallsPerUser"`
	DailyCalls        int `json:"dailyCalls"`
}

// AgentDPIAV1 is the v1 wire form of AgentDPIA.
type AgentDPIAV1 struct {
	Owner     string `json:"owner"`
	Reference string `json:"reference"`
}

// AgentProfileSpec is the spec of an AgentProfile resource: what an agent
// may do. Which workloads may use it is a WorkloadBinding (#3756).
type AgentProfileSpec struct {
	Principal string         `json:"principal"`
	Grants    []AgentGrantV1 `json:"grants,omitempty"`
	Quota     AgentQuotaV1   `json:"quota"`
	DPIA      *AgentDPIAV1   `json:"dpia,omitempty"`
	Sandbox   *AgentSandbox  `json:"sandbox,omitempty"`
	Harness   *AgentHarness  `json:"harness,omitempty"`
	// SessionVisibility is who reads an Autonomous agentøkt's content: Team (default) or ApproverOnly (F177).
	// A Delegated agentøkt is for its person and app only, so the field is 400 there.
	SessionVisibility string `json:"sessionVisibility,omitempty"`
	// RunDeadline is each kjøring's deadline as a Go duration ("15m"), 5m to maxRunDeadline; empty is the
	// platform default. Locked with the generation an agentøkt runs under (okter-design part 6.3).
	RunDeadline string `json:"runDeadline,omitempty"`
}

// AgentSandbox is reserved (#3717 point 10): exactly one of preset, toolchain or image.
// Only an empty object or preset standard is accepted yet; both mean no sandbox field.
type AgentSandbox struct {
	Preset    *string         `json:"preset,omitempty"`
	Toolchain json.RawMessage `json:"toolchain,omitempty"`
	Image     json.RawMessage `json:"image,omitempty"`
}

// GrantStatus is the approval state of one grant.
type GrantStatus struct {
	ServerRef    TypedRef   `json:"serverRef"`
	ContentHash  string     `json:"contentHash,omitempty"`
	Granted      bool       `json:"granted"`
	GrantedBy    *Actor     `json:"grantedBy,omitempty"`
	GrantedAt    *time.Time `json:"grantedAt,omitempty"`
	MissingTools []string   `json:"missingTools,omitempty"`
	// Basis is Level when the server's consumer access level gave the grant
	// (F183), Consent when a person did. Set only by fleet-control.
	Basis  string `json:"basis,omitempty"`
	Reason string `json:"reason,omitempty"`
	// revokedAt is the first revocation of the grant or of its server since the grant; never sent.
	revokedAt *time.Time
}

// AgentProfileStatus is the status of an AgentProfile resource.
type AgentProfileStatus struct {
	ObservedGeneration   int64                      `json:"observedGeneration,omitempty"`
	PublishedGeneration  int                        `json:"publishedGeneration,omitempty"`
	PublishedContentHash string                     `json:"publishedContentHash,omitempty"`
	ContentHash          string                     `json:"contentHash,omitempty"` // generations/{n} only
	SubmittedBy          *Actor                     `json:"submittedBy,omitempty"`
	ApprovedAt           *time.Time                 `json:"approvedAt,omitempty"`
	ExpiresAt            *time.Time                 `json:"expiresAt,omitempty"`
	Pending              *Pending[AgentProfileSpec] `json:"pending,omitempty"`
	// needsResubmit: the pending generation has no person as submitter (a seeded draft), so nobody can
	// approve it until a person submits it again. Shown as condition ResubmitRequired.
	needsResubmit bool
	Grants        []GrantStatus `json:"grants,omitempty"`
	// AwaitingOperatorApproval: the pending generation makes the profile Autonomous for the first time, and team copilot has not approved it (F154).
	AwaitingOperatorApproval bool        `json:"awaitingOperatorApproval,omitempty"`
	OperatorApprovedBy       *Actor      `json:"operatorApprovedBy,omitempty"`
	Conditions               []Condition `json:"conditions,omitempty"`
}

// AgentProfileV1 is the AgentProfile resource.
type AgentProfileV1 struct {
	APIVersion string             `json:"apiVersion"`
	Kind       string             `json:"kind"`
	Metadata   ObjectMeta         `json:"metadata"`
	Spec       AgentProfileSpec   `json:"spec"`
	Status     AgentProfileStatus `json:"status"`
}

// AgentHarness is reserved (F179): exactly one of preset or image. Only a preset from
// harnessPresets (F178) is accepted yet; {} means no field, and Fleet chooses per run type.
type AgentHarness struct {
	Preset *string         `json:"preset,omitempty"`
	Image  json.RawMessage `json:"image,omitempty"`
}

var harnessPresets = []string{"opencode", "openai-agents"}
