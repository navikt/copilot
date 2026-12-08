import { APPROVAL_RULE, approvalRule } from "./fleet-approval";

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
