import { reasonEntry } from "@/lib/fleet/reasons";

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

export function mapControllerError({ status, reason, fields }: { status: number; reason?: string; fields: string[] }) {
  // A reused key with another body: 409 Conflict since R6, 400 BadRequest from older controllers.
  const keyProblem = (status === 409 && reason === "Conflict") || (status === 400 && reason === "BadRequest");
  if (keyProblem && fields.includes("idempotency-key")) {
    return new FleetV1Error(400, "invalid_request", [{ field: "idempotency-key", code: "invalid_request" }]);
  }
  const entry = reasonEntry(reason);
  const rule = entry?.v1;
  if (!rule) {
    // The reason itself is controller-supplied text.
    console.warn(entry ? "Fleet v1 received an out-of-scope reason" : "Fleet v1 received an unmapped reason");
    return unavailable();
  }
  const [httpStatus, code, field] = rule;
  return new FleetV1Error(httpStatus, code, field ? [{ field, code }] : undefined);
}
