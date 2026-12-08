export class FleetV1Error extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    readonly causes?: { field: string; code?: string }[]
  ) {
    super(code);
  }

  get body() {
    return { code: this.code, ...(this.causes && { causes: this.causes }) };
  }
}

export const unavailable = () => new FleetV1Error(503, "dependency_unavailable");

const rules = new Map<string, readonly [number, string, string?]>();
function map(status: number, code: string, reasons: string, field?: string) {
  for (const reason of reasons.split(" ")) rules.set(reason, [status, code, field]);
}

map(
  409,
  "stale_precondition",
  "StaleResourceVersion GenerationNotPending FromGenerationMismatch ContentHashMismatch GrantRevokedSinceApproval"
);
map(410, "approval_expired", "Expired");
map(409, "already_exists", "AlreadyExists AlreadyGranted RepositoryAlreadyBound");
map(409, "registry_name_taken", "RegistryNameTaken RegistryNameNotYours", "spec.registry.name");
map(409, "registry_name_taken", "ClientIDInUse", "spec.identity.clientId");
map(
  409,
  "blocked",
  "ContentBlocked GenerationBlocked ContentRefused GenerationRevoked ServerRevoked ProfileRevoked RollbackRevoked"
);
map(
  403,
  "forbidden",
  "NotPlatformTeam NotOperatorTeam SelfApproval NotServerOwnerTeam ApproverNoOid SubmitterNotPerson AppNotPreAuthorized"
);
map(401, "invalid_credentials", "PersonTokenRequired");
map(
  400,
  "invalid_request",
  "BadRequest Invalid ReasonRequired KindMismatch NameMismatch NamespaceMismatch MethodNotAllowed RollbackTargetNotApproved RollbackTargetNotEligible"
);
map(422, "invalid_spec", "RosRequired", "spec.rosRef");
map(422, "invalid_spec", "InvalidSnapshot");
map(404, "not_found", "NotFound NotPublished NoActiveGrant GrantNotInGeneration");
map(413, "request_too_large", "RequestTooLarge");
map(429, "rate_limited", "OverTeamBudget");
map(
  503,
  "dependency_unavailable",
  "ConsoleUnavailable ServiceUnavailable IssuerNotConfigured IdentityLookupFailed UnknownClient"
);

const unreachable = new Set(
  "AlreadyKilling AppAlreadyKnown JobNotActive KillSwitchOn LeaseEnded NotTeamMember OrdererUnknown OverSnapshotBudget".split(
    " "
  )
);

export function mapControllerError({ status, reason, fields }: { status: number; reason?: string; fields: string[] }) {
  if (status === 400 && reason === "BadRequest" && fields.includes("idempotency-key")) {
    return new FleetV1Error(400, "invalid_request", [{ field: "idempotency-key", code: "invalid_request" }]);
  }
  const rule = rules.get(reason ?? "");
  if (!rule) {
    // The reason itself is controller-supplied text.
    console.warn(
      unreachable.has(reason ?? "")
        ? "Fleet v1 received an out-of-scope reason"
        : "Fleet v1 received an unmapped reason"
    );
    return unavailable();
  }
  const [httpStatus, code, field] = rule;
  return new FleetV1Error(httpStatus, code, field ? [{ field, code }] : undefined);
}
