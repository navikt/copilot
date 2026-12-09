// Package jobchannel is the worker's side of the fleet-control job contract
// (apps/fleet-control/docs/fleet-runtime-job-contract.md).
package jobchannel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Heartbeat commands. Anything else is treated as a stop by the supervisor.
const (
	CmdContinue = "continue"
	CmdCancel   = "cancel"
	CmdKill     = "kill"
)

// Run end reasons a worker may report (fleet-control's workerReasons). Complete
// takes Completed or AwaitingInput; fail takes the others.
const (
	ReasonCompleted        = "Completed"
	ReasonAwaitingInput    = "AwaitingInput"
	ReasonInterrupted      = "Interrupted"
	ReasonSandboxRejected  = "SandboxRejected"
	ReasonHarnessError     = "HarnessError"
	ReasonTokenUnavailable = "TokenUnavailable"
)

// Ref names one held lease on one run. It is the heartbeat body and part of
// every finish body.
type Ref struct {
	RunUID  string `json:"run_uid"`
	LeaseID string `json:"lease_id"`
}

// Profile is the AgentProfile generation the run was created under.
type Profile struct {
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Generation int64  `json:"generation"`
}

// Lease is the 200 body of claim. Fields a newer server adds are ignored.
// LeaseExpiresAt is fleet-control's clock and is never used: only the local
// send time plus LeaseTTLSeconds counts.
type Lease struct {
	Ref
	LeaseTTLSeconds int             `json:"lease_ttl_seconds"`
	LeaseExpiresAt  time.Time       `json:"lease_expires_at"`
	SessionUID      string          `json:"session_uid"`
	Namespace       string          `json:"namespace"`
	Session         string          `json:"session"`
	Trigger         string          `json:"trigger"`
	TraceID         string          `json:"trace_id"`
	Deadline        time.Time       `json:"deadline"`
	Profile         Profile         `json:"profile"`
	Message         json.RawMessage `json:"message"`
	Resume          json.RawMessage `json:"resume,omitempty"`
}

// HeartbeatResponse is the 200 body of heartbeat.
type HeartbeatResponse struct {
	Command         string    `json:"command"`
	LeaseTTLSeconds int       `json:"lease_ttl_seconds"`
	LeaseExpiresAt  time.Time `json:"lease_expires_at"`
}

// Channel is how a worker reaches fleet-control. Claim returns ok=false when no
// job is eligible. A 410 from any call is reported as an error matching ErrGone.
// Implementations must honour ctx; callers still do not wait on a call that ignores it.
type Channel interface {
	Claim(ctx context.Context, claimToken string) (l Lease, ok bool, err error)
	Heartbeat(ctx context.Context, ref Ref) (HeartbeatResponse, error)
	Complete(ctx context.Context, ref Ref, reason, message string) error
	Fail(ctx context.Context, ref Ref, reason, message string) error
}

// ErrGone means the lease has expired or ended (HTTP 410). Retrying cannot help.
var ErrGone = errors.New("lease gone")

// StatusError is an unexpected HTTP status. The body is never kept: it is plain
// text from the server and may echo request content.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("fleet-control returned HTTP %d", e.Code) }

var (
	claimTokenRE = regexp.MustCompile(`^[A-Za-z0-9._-]{16,128}$`)
	uuidRE       = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	reasonRE     = regexp.MustCompile(`^[A-Za-z]{1,64}$`)
)

// maxMessage is the contract's limit in bytes.
const maxMessage = 500

// ValidClaimToken reports whether s is an acceptable worker-chosen claim token.
func ValidClaimToken(s string) bool { return claimTokenRE.MatchString(s) }

// MaxTTLSeconds is the longest lease fleet-control grants (FLEET_RUNTIME_LEASE_TTL
// is limited to 10 minutes). A longer ttl from a server is not trusted.
const MaxTTLSeconds = 600

// TTLInRange reports whether a ttl from a heartbeat answer is believable. Zero
// is valid there: kill carries it.
func TTLInRange(sec int) bool { return sec >= 0 && sec <= MaxTTLSeconds }

// validRef reports whether both ids are lowercase UUIDs, as fleet-control requires.
func validRef(r Ref) bool { return uuidRE.MatchString(r.RunUID) && uuidRE.MatchString(r.LeaseID) }

// CheckLease rejects a claim answer the worker must not run: a malformed run or
// lease id, or no remaining TTL (an older server that omits it would otherwise give a
// job that is already past its deadline, or one that never ends).
func CheckLease(l Lease) error {
	if !validRef(l.Ref) {
		return errors.New("claim returned an invalid run_uid or lease_id")
	}
	if l.LeaseTTLSeconds <= 0 || l.LeaseTTLSeconds > MaxTTLSeconds {
		return errors.New("claim returned no usable lease_ttl_seconds")
	}
	return nil
}

func checkFinish(ref Ref, reason, message string) error {
	switch {
	case !validRef(ref):
		return errors.New("invalid run or lease id")
	case !reasonRE.MatchString(reason):
		return errors.New("invalid reason")
	case len(message) > maxMessage:
		return errors.New("result message too long")
	}
	return nil
}
