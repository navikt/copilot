// Package actorjwt verifies Substrate actor JWTs and reads the job attempt they name.
package actorjwt

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

// Claims are the signature-verified claims of a Substrate actor JWT.
// Signature and key handling belong to the Verifier; Parse checks what the token is for.
type Claims struct {
	Issuer    string
	Subject   string
	Audience  []string
	NotBefore time.Time
	Expires   time.Time
}

// Actor is what a verified token's sub names: a kjøring, actor/fleet-<team>/r-<runUID> (#3812), or
// the older job attempt, actor/fleet-<team>/j-<job>-<attempt> (design ch. 1). Exactly one of RunUID
// and JobID/Attempt is set.
type Actor struct {
	Team    string
	JobID   string
	Attempt string
	RunUID  string
}

// ErrInvalidToken from a Verifier means a bad token (401). Any other Verifier error is an outage (503).
var ErrInvalidToken = errors.New("invalid token")

// ClockSkew is the tolerance on exp and nbf.
const ClockSkew = 60 * time.Second

// subRe: fleet-<team> is a namespace name (DNS-1123 label, at most 63), job and attempt are canonical
// positive integers. worker-for-actor/ tokens and every other shape fail.
var subRe = regexp.MustCompile(`^actor/(fleet-[a-z0-9](?:[-a-z0-9]{0,55}[a-z0-9])?)/j-([1-9][0-9]{0,17})-([1-9][0-9]{0,8})$`)

// runSubRe: a kjøring's run uid is a lowercase UUID.
var runSubRe = regexp.MustCompile(`^actor/(fleet-[a-z0-9](?:[-a-z0-9]{0,55}[a-z0-9])?)/r-([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)

// Parse checks the claims against the pinned issuer and audience and returns the attempt they name.
// ok is false for any claim that does not fit.
func Parse(cl Claims, issuer, audience string, now time.Time) (Actor, bool) {
	if cl.Issuer != issuer || len(cl.Audience) != 1 || cl.Audience[0] != audience ||
		cl.Expires.IsZero() || !now.Before(cl.Expires.Add(ClockSkew)) ||
		cl.NotBefore.IsZero() || now.Before(cl.NotBefore.Add(-ClockSkew)) {
		return Actor{}, false
	}
	if m := runSubRe.FindStringSubmatch(cl.Subject); m != nil {
		return Actor{Team: strings.TrimPrefix(m[1], "fleet-"), RunUID: m[2]}, true
	}
	m := subRe.FindStringSubmatch(cl.Subject)
	if m == nil {
		return Actor{}, false
	}
	return Actor{Team: strings.TrimPrefix(m[1], "fleet-"), JobID: m[2], Attempt: m[3]}, true
}
