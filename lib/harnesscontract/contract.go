// Package harnesscontract holds the types and JSON Schemas of Fleet harness
// contract v1: the HTTP interface between the Fleet worker and the adapter that
// wraps a harness inside the actor (navikt/copilot#3815).
//
// Adapter output is a claim, never evidence. Gateway, proxies and worker own
// every guarantee; these types only describe the wire format.
package harnesscontract

import "encoding/json"

// ContractVersion is the major version this package implements.
const ContractVersion = 1

// PlaceholderAuthorization is the only Authorization value an adapter sends to
// the egress proxy. The proxy strips it and adds the real credential.
const PlaceholderAuthorization = "Bearer fleet-placeholder"

// MaxEventBytes is the limit for one encoded SSE event.
const MaxEventBytes = 64 << 10

// DefaultEventCap is the default size of the adapter's event ring.
const DefaultEventCap = 10000

// Environment variable names the worker sets for the adapter.
const (
	EnvContractVersion = "FLEET_CONTRACT_VERSION"
	EnvModelOpenAIURL  = "FLEET_MODEL_OPENAI_BASE_URL"
	EnvModelGeminiURL  = "FLEET_MODEL_GEMINI_BASE_URL"
	EnvModels          = "FLEET_MODELS"
	EnvMCPServers      = "FLEET_MCP_SERVERS"
	EnvControlToken    = "FLEET_CONTROL_TOKEN"
	EnvWorkdir         = "FLEET_WORKDIR"
	EnvOutdir          = "FLEET_OUTDIR"
	EnvStatedir        = "FLEET_STATEDIR"
	EnvTraceparent     = "FLEET_TRACEPARENT"
	EnvSession         = "FLEET_SESSION"
	EnvRun             = "FLEET_RUN"
	// EnvTestEventCap lowers the event ring for conformance runs only. The spec
	// says "runner-configurable for tests" without naming the variable.
	EnvTestEventCap = "FLEET_TEST_EVENT_CAP"
)

// Triggers of a turn.
const (
	TriggerCreate   = "Create"
	TriggerMessage  = "Message"
	TriggerDecision = "Decision"
)

// Decisions in a resume.
const (
	DecisionApprove = "Approve"
	DecisionReject  = "Reject"
)

// TurnRequest is the body of POST /turns.
type TurnRequest struct {
	ContractVersion int      `json:"contractVersion"`
	Run             string   `json:"run"`
	TurnID          string   `json:"turnID"`
	Trigger         string   `json:"trigger"`
	Message         *Message `json:"message,omitempty"`
	Resume          *Resume  `json:"resume,omitempty"`
	Deadline        string   `json:"deadline"`
	MCPUntil        *string  `json:"mcpUntil"`
}

// Message is user input for Create and Message turns.
type Message struct {
	Text        string       `json:"text"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

// Attachment is a file the worker copied into FLEET_WORKDIR.
type Attachment struct {
	Path      string `json:"path"`
	MediaType string `json:"mediaType"`
}

// Resume continues a suspended run after an approval decision.
type Resume struct {
	InputRequest string    `json:"inputRequest"`
	SuspendedRun string    `json:"suspendedRun"`
	Decision     string    `json:"decision"`
	Reason       string    `json:"reason,omitempty"`
	ToolCall     *ToolCall `json:"toolCall,omitempty"`
}

// ToolCall is the approved call. ArgumentsCanonical is the gateway's stored JCS
// bytes, base64; it is never parsed and reserialised.
type ToolCall struct {
	Server             string `json:"server"`
	Tool               string `json:"tool"`
	ArgumentsCanonical string `json:"argumentsCanonical"`
}

// TurnAccepted is the 202 body of POST /turns.
type TurnAccepted struct {
	TurnID string `json:"turnID"`
}

// ErrorResponse is the 4xx body of POST /turns and POST /cancel.
type ErrorResponse struct {
	Reason string `json:"reason"`
	Field  string `json:"field,omitempty"`
}

// Error reasons of POST /turns.
const (
	ReasonInvalidField   = "InvalidField"
	ReasonTurnConflict   = "TurnConflict"
	ReasonTurnInProgress = "TurnInProgress"
	ReasonRunFinished    = "RunFinished"
)

// CancelRequest is the body of POST /cancel.
type CancelRequest struct {
	Reason string `json:"reason"`
}

// CancelResponse is the 202 body of POST /cancel.
type CancelResponse struct {
	State string `json:"state"`
}

// Health is the body of GET /healthz.
type Health struct {
	ContractVersion int      `json:"contractVersion"`
	Harness         string   `json:"harness"`
	Version         string   `json:"version"`
	Features        []string `json:"features"`
}

// Event types on GET /events.
const (
	EventMessageStarted    = "message.started"
	EventMessageDelta      = "message.delta"
	EventMessageCompleted  = "message.completed"
	EventToolCallStarted   = "tool.call.started"
	EventToolCallCompleted = "tool.call.completed"
	EventError             = "error"
	EventStateSaved        = "state.saved"
	EventTurnFinished      = "turn.finished"
)

// Outcomes of turn.finished.
const (
	OutcomeCompleted     = "Completed"
	OutcomeAwaitingInput = "AwaitingInput"
	OutcomeError         = "Error"
	OutcomeCancelled     = "Cancelled"
)

// Reasons of turn.finished, from the cause catalogue (#3799).
const (
	ReasonHarnessError      = "HarnessError"
	ReasonDeadlineExceeded  = "DeadlineExceeded"
	ReasonIncompatibleState = "IncompatibleState"
	ReasonStateSaveFailed   = "StateSaveFailed"
	ReasonInterrupted       = "Interrupted"
	ReasonCancel            = "Cancel"
	ReasonTokenExpiring     = "TokenExpiring"
)

// TurnFinished is the data of the terminal event.
type TurnFinished struct {
	Outcome      string `json:"outcome"`
	Reason       string `json:"reason,omitempty"`
	InputRequest string `json:"inputRequest,omitempty"`
}

// StateSaved is the data of state.saved.
type StateSaved struct {
	StateVersion int `json:"stateVersion"`
}

// Frame is one SSE event as sent: id, type and the raw data bytes.
type Frame struct {
	ID   int64
	Type string
	Data json.RawMessage
}

// Manifest is OUTDIR/manifest.json.
type Manifest struct {
	ManifestVersion int        `json:"manifestVersion"`
	Artifacts       []Artifact `json:"artifacts"`
}

// Artifact is one manifest entry.
type Artifact struct {
	Path         string `json:"path"`
	Kind         string `json:"kind"`
	ProposalType string `json:"proposalType,omitempty"`
	MediaType    string `json:"mediaType"`
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size"`
	Schema       string `json:"schema,omitempty"`
}

// StateHeader is the header of STATEDIR/{in,out}/state.json.
type StateHeader struct {
	StateVersion int `json:"stateVersion"`
}
