package fleetv1

import "log"

type rule struct {
	status int
	code   string
	field  string
}

var unavailable = &PublicError{Status: 503, Code: "dependency_unavailable"}

// reasonMap maps private reasons (internal/api/reasons.json) to public causes.
var reasonMap = map[string]rule{
	"StaleResourceVersion": {409, "stale_precondition", ""}, "GenerationNotPending": {409, "stale_precondition", ""},
	"FromGenerationMismatch": {409, "stale_precondition", ""}, "ContentHashMismatch": {409, "stale_precondition", ""},
	"GrantRevokedSinceApproval": {409, "stale_precondition", ""},
	"Expired":                   {410, "approval_expired", ""},
	"AlreadyExists":             {409, "already_exists", ""}, "AlreadyGranted": {409, "already_exists", ""},
	"RegistryNameTaken": {409, "registry_name_taken", "spec.registry.name"}, "RegistryNameNotYours": {409, "registry_name_taken", "spec.registry.name"},
	"ClientIDInUse":  {409, "registry_name_taken", "spec.identity.clientId"},
	"ContentBlocked": {409, "blocked", ""}, "GenerationBlocked": {409, "blocked", ""}, "ContentRefused": {409, "blocked", ""},
	"GenerationRevoked": {409, "blocked", ""}, "ServerRevoked": {409, "blocked", ""}, "ProfileRevoked": {409, "blocked", ""},
	"RollbackRevoked": {409, "blocked", ""},
	"NotPlatformTeam": {403, "forbidden", ""}, "NotOperatorTeam": {403, "forbidden", ""}, "SelfApproval": {403, "forbidden", ""},
	"NotServerOwnerTeam": {403, "forbidden", ""}, "ApproverNoOid": {403, "forbidden", ""}, "SubmitterNotPerson": {403, "forbidden", ""},
	"AppNotPreAuthorized": {403, "forbidden", ""},
	"PersonTokenRequired": {401, "invalid_credentials", ""},
	"BadRequest":          {400, "invalid_request", ""}, "Invalid": {400, "invalid_request", ""}, "ReasonRequired": {400, "invalid_request", ""},
	"KindMismatch": {400, "invalid_request", ""}, "NameMismatch": {400, "invalid_request", ""}, "NamespaceMismatch": {400, "invalid_request", ""},
	"RequestTooLarge":  {413, "request_too_large", ""},
	"MethodNotAllowed": {400, "invalid_request", ""}, "RollbackTargetNotApproved": {400, "invalid_request", ""}, "RollbackTargetNotEligible": {400, "invalid_request", ""},
	"RosRequired": {422, "invalid_spec", "spec.rosRef"}, "InvalidSnapshot": {422, "invalid_spec", ""},
	"NotFound": {404, "not_found", ""}, "NotPublished": {404, "not_found", ""}, "NoActiveGrant": {404, "not_found", ""}, "GrantNotInGeneration": {404, "not_found", ""},
	"OverTeamBudget":     {429, "rate_limited", ""},
	"ConsoleUnavailable": {503, "dependency_unavailable", ""}, "ServiceUnavailable": {503, "dependency_unavailable", ""}, "IssuerNotConfigured": {503, "dependency_unavailable", ""},
	"IdentityLookupFailed": {503, "dependency_unavailable", ""},
	"UnknownClient":        {503, "dependency_unavailable", ""},
}

// notReachable reasons belong to deployment-local APIs (kill switch, jobs, snapshots.
var notReachable = map[string]bool{
	"KillSwitchOn": true, "AlreadyKilling": true, "JobNotActive": true, "LeaseEnded": true, "NotTeamMember": true, "OrdererUnknown": true, "OverSnapshotBudget": true,
	"AppAlreadyKnown":        true,
	"RepositoryAlreadyBound": true,
	"Unauthorized":           true, "Forbidden": true, "WorkflowNotAllowed": true, // applysets, fleet-ci only
}

// MapReason fails closed: an unknown or not-reachable reason is a logged 503.
func MapReason(reason string) *PublicError {
	r, ok := reasonMap[reason]
	if !ok {
		log.Printf("fleetv1: unmapped private reason %q", reason)
		return unavailable
	}
	e := &PublicError{Status: r.status, Code: r.code}
	if r.field != "" {
		e.Causes = []Cause{{Field: r.field, Code: r.code}}
	}
	return e
}
