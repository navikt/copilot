package auth

import (
	"context"
	"encoding/json"
	"errors"
	"os"
)

// SmokeName is the pre-authorized app the dev smoke runs as (fleet-smoke design, copilot-intern).
const SmokeName = "dev-gcp:copilot:fleet-smoke"

// SmokeClientIDFromEnv returns fleet-smoke's client id when FLEET_SMOKE_ENABLED is exactly "true", else "".
// With the flag on, NAIS_CLUSTER_NAME must be exactly dev-gcp and AZURE_APP_PRE_AUTHORIZED_APPS must hold
// exactly one entry named SmokeName with a lowercase UUID; anything else is an error, so startup is refused.
// No fallback to a free env variable.
func SmokeClientIDFromEnv() (string, error) {
	if os.Getenv("FLEET_SMOKE_ENABLED") != "true" {
		return "", nil
	}
	if os.Getenv("NAIS_CLUSTER_NAME") != "dev-gcp" {
		return "", errors.New("FLEET_SMOKE_ENABLED is allowed only in dev-gcp")
	}
	var apps []struct {
		Name     string `json:"name"`
		ClientID string `json:"clientId"`
	}
	if err := json.Unmarshal([]byte(os.Getenv("AZURE_APP_PRE_AUTHORIZED_APPS")), &apps); err != nil {
		return "", errors.New("FLEET_SMOKE_ENABLED: AZURE_APP_PRE_AUTHORIZED_APPS is not valid JSON")
	}
	id, n := "", 0
	for _, a := range apps {
		if a.Name == SmokeName {
			id, n = a.ClientID, n+1
		}
	}
	if n != 1 || !uuidRe.MatchString(id) {
		return "", errors.New("FLEET_SMOKE_ENABLED: AZURE_APP_PRE_AUTHORIZED_APPS needs exactly one " + SmokeName + " with a lowercase UUID")
	}
	return id, nil
}

// Smoke returns the oid of a valid app token (idtyp app) whose azp is exactly smokeID. Anything else,
// a person token from the same client included, is ErrUnauthorized. An empty smokeID admits nobody.
func (a *Authz) Smoke(ctx context.Context, header, smokeID string) (oid string, err error) {
	if smokeID == "" {
		return "", ErrUnauthorized
	}
	claims, err := a.Introspect(ctx, header)
	if err != nil {
		return "", err
	}
	if claims.Idtyp != "app" || claims.Azp != smokeID || !uuidRe.MatchString(claims.Oid) {
		return "", ErrUnauthorized
	}
	return claims.Oid, nil
}
