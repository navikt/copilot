// @vitest-environment node
import { readFileSync } from "node:fs";
import { expect, it, vi } from "vitest";
import { mapControllerError } from "./errors";

const reasons: string[] = JSON.parse(
  readFileSync(new URL("../../../../fleet-control/internal/api/reasons.json", import.meta.url), "utf8")
);
const outOfScope = [
  "AlreadyKilling",
  "AppAlreadyKnown",
  "AutonomousNoMCP",
  "BindingNarrowed",
  "BindingNotReady",
  "BindingRevoked",
  "ChangedOutsideGit",
  "ClientIDChanged",
  "Conflict",
  "ExistsOutsideGit",
  "JobNameAmbiguous",
  "JobNotActive",
  "KillSwitchOn",
  "LeaseEnded",
  "McpUnavailable",
  "NotTeamMember",
  "OperationConflict",
  "OperatorApprovalNotNeeded",
  "OrdererUnknown",
  "OverSnapshotBudget",
  "PersonDraftPending",
  "PrincipalMismatch",
  "ProfilePrincipalChanged",
  "StaleRun",
  "WorkloadInUse",
];

it.each([
  ["AlreadyExists", "error-already-exists.json"],
  ["ContentBlocked", "error-blocked.json"],
  ["RegistryNameTaken", "error-registry-name.json"],
  ["StaleResourceVersion", "error-stale.json"],
])("matches the public fixture for %s", (reason, fixture) => {
  const expected = JSON.parse(readFileSync(new URL(`./testdata/${fixture}`, import.meta.url), "utf8"));
  const problem = mapControllerError({ status: 409, reason, fields: [] });
  expect(problem.status).toBe(409);
  expect({ error: problem.body }).toEqual(expected);
});

it.each(reasons)("maps controller reason %s explicitly", (reason) => {
  const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
  try {
    const problem = mapControllerError({ status: 500, reason, fields: [] });
    if (outOfScope.includes(reason)) {
      expect(problem.body).toEqual({ code: "dependency_unavailable" });
      expect(warn).toHaveBeenCalledWith("Fleet v1 received an out-of-scope reason");
    } else {
      expect(warn).not.toHaveBeenCalled();
    }
  } finally {
    warn.mockRestore();
  }
});
