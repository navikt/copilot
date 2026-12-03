import reasons from "../../../fleet-control/internal/api/reasons.json";
import { APPROVAL_RULE, approvalRule, REASON_TEXT } from "./fleet-approval";

describe("rule text", () => {
  it("lists every fleet-control reason, and only those", () => {
    expect(Object.keys(REASON_TEXT).sort()).toEqual([...reasons].sort());
  });
});

describe("approvalRule", () => {
  it("says dev publishes at once and does not reach GitHub Copilot", () => {
    expect(approvalRule("dev-gcp")).toMatch(/med en gang/);
    expect(approvalRule("dev-gcp")).toMatch(/GitHub Copilot kan ikke bruke det/);
  });
  it("keeps the approval rule in prod and for an unknown cluster", () => {
    expect(approvalRule("prod-gcp")).toBe(APPROVAL_RULE);
    expect(approvalRule("")).toBe(APPROVAL_RULE);
  });
});
