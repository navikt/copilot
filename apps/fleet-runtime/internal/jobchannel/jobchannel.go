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

// Lease is the 200 body of claim. Fields a newer server adds are ignored.
// LeaseExpiresAt is fleet-control's clock and is never used: only the local
// send time plus LeaseTTLSeconds counts.
type Lease struct {
	LeaseID         string          `json:"lease_id"`
	LeaseTTLSeconds int             `json:"lease_ttl_seconds"`
	LeaseExpiresAt  time.Time       `json:"lease_expires_at"`
	JobID           int64           `json:"job_id"`
	Team            string          `json:"team"`
	Kind            string          `json:"kind"`
	Params          json.RawMessage `json:"params"`
	Attempt         int             `json:"attempt"`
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
	Heartbeat(ctx context.Context, leaseID string) (HeartbeatResponse, error)
	Complete(ctx context.Context, leaseID, code, message string) error
	Fail(ctx context.Context, leaseID, code, message string) error
}

// ErrGone means the lease has expired or ended (HTTP 410). Retrying cannot help.
var ErrGone = errors.New("lease gone")

// StatusError is an unexpected HTTP status. The body is never kept: it is plain
// text from the server and may echo request content.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("fleet-control returned HTTP %d", e.Code) }

var (
	claimTokenRE = regexp.MustCompile(`^[A-Za-z0-9._-]{16,128}$`)
	leaseIDRE    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	codeRE       = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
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

// CheckLease rejects a claim answer the worker must not run: a malformed lease
// id, or no remaining TTL (an older server that omits it would otherwise give a
// job that is already past its deadline, or one that never ends).
func CheckLease(l Lease) error {
	if !leaseIDRE.MatchString(l.LeaseID) {
		return errors.New("claim returned an invalid lease_id")
	}
	if l.LeaseTTLSeconds <= 0 || l.LeaseTTLSeconds > MaxTTLSeconds {
		return errors.New("claim returned no usable lease_ttl_seconds")
	}
	return nil
}

func checkFinish(leaseID, code, message string) error {
	switch {
	case !leaseIDRE.MatchString(leaseID):
		return errors.New("invalid lease id")
	case !codeRE.MatchString(code):
		return errors.New("invalid result code")
	case len(message) > maxMessage:
		return errors.New("result message too long")
	}
	return nil
}
