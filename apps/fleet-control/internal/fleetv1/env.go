// Package fleetv1 is the public /api/fleet/v1 contract: environment, handles,
// cursors, error causes, read envelope, paging and approval policy. It has no
// HTTP, Next.js or Entra dependency; backends are plugged in through Backend.
package fleetv1

import "fmt"

// Env is a Nais environment; only ParseEnv turns input into one.
type Env string

// The two environments of the contract.
const (
	Dev  Env = "dev-gcp"
	Prod Env = "prod-gcp"
)

// ParseEnv is the only way user input becomes an Env.
func ParseEnv(s string) (Env, error) {
	switch Env(s) {
	case Dev, Prod:
		return Env(s), nil
	}
	return "", &PublicError{Status: 400, Code: "invalid_environment"}
}

func (e Env) valid() bool { return e == Dev || e == Prod }

// CheckProfileCluster enforces spec.identity.cluster == environment.
func CheckProfileCluster(env Env, cluster string) error {
	if !env.valid() || cluster != string(env) {
		return &PublicError{Status: 422, Code: "invalid_spec", Causes: []Cause{{Field: "spec.identity.cluster", Code: "invalid_spec"}}}
	}
	return nil
}

// Cause names the field and public code behind a refusal.
type Cause struct {
	Field string `json:"field"`
	Code  string `json:"code"`
}

// PublicError is the only error shape a v1 client sees.
type PublicError struct {
	Status int     `json:"-"`
	Code   string  `json:"code"`
	Causes []Cause `json:"causes,omitempty"`
}

func (e *PublicError) Error() string { return fmt.Sprintf("%d %s", e.Status, e.Code) }
