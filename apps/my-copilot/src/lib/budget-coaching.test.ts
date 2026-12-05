import { describe, expect, it } from "vitest";
import { getBudgetTip } from "./budget-coaching";

const now = new Date("2026-01-15T12:00:00Z");
const knownBudget = { budgetAmount: 100, consumedAmount: 80, budgetKnown: true, consumedKnown: true };
const opus = { model: "claude-opus-4.8", interactions: 30 };
const sol = { model: "gpt-6.1-sol", interactions: 31 };
const chat = {
  chat_mode_data_known: true,
  chat_agent_requests: 15,
  chat_ask_requests: 2,
  chat_edit_requests: 1,
  chat_plan_requests: 1,
  chat_custom_requests: 1,
};

function activity(previousInteractions = 30, recentInteractions = 39, previousCredits = 30, recentCredits = 39) {
  return Array.from({ length: 16 }, (_, index) => ({
    day: `2026-01-${String(index + 1).padStart(2, "0")}`,
    reported: index < 14,
    activity_data_known: index < 14,
    interactions: index === 0 ? previousInteractions : index === 7 ? recentInteractions : 0,
    credits: index === 0 ? previousCredits : index === 7 ? recentCredits : 0,
  }));
}

describe("getBudgetTip", () => {
  it("returns no tip without data", () => {
    expect(getBudgetTip({ now })).toBeNull();
  });

  it("returns no tip when the daily response has the wrong shape", () => {
    expect(getBudgetTip({ now, daily: JSON.parse('{"error":"unavailable"}') })).toBeNull();
  });

  it("requires a known last report day", () => {
    const daily = activity().map((row) => ({ ...row, reported: undefined }));
    expect(getBudgetTip({ now, daily })).toBeNull();
  });

  it.each([
    ["previous", 3],
    ["recent", 10],
  ])("rejects a zero-filled gap in the %s period", (_, missing) => {
    const daily = activity();
    daily[missing].reported = false;
    expect(getBudgetTip({ now, daily })).toBeNull();
  });

  it("rejects a missing calendar day even if a duplicate keeps the row count unchanged", () => {
    const daily = activity();
    daily[3] = { ...daily[4] };
    expect(getBudgetTip({ now, daily })).toBeNull();
  });

  it("rejects partial activity metrics on the last report day rather than moving the window back", () => {
    const daily = activity();
    daily[13].activity_data_known = false;
    expect(getBudgetTip({ now, daily })).toBeNull();
  });

  it("accepts reported zeros and ignores the trailing days without reports", () => {
    expect(getBudgetTip({ now, daily: activity() })?.category).toBe("more-activity");
  });

  it("requires at least 30 interactions in the earlier week", () => {
    expect(getBudgetTip({ now, daily: activity(29, 39, 29, 39) })).toBeNull();
  });

  it("requires at least 30 percent more interactions", () => {
    expect(getBudgetTip({ now, daily: activity(30, 38, 30, 38) })).toBeNull();
  });

  it("cannot compare cost per interaction to a zero baseline", () => {
    expect(getBudgetTip({ now, daily: activity(30, 39, 0, 0) })).toBeNull();
  });

  it.each([
    [34, "more-activity"],
    [33.99, null],
    [46, "more-activity"],
    [46.01, null],
  ])("applies the inclusive ±15 percent cost-per-interaction bounds at %s credits", (credits, tip) => {
    expect(getBudgetTip({ now, daily: activity(30, 40, 30, credits) })?.category ?? null).toBe(tip);
  });

  it("tips at exactly 30 Opus events", () => {
    expect(getBudgetTip({ now, usage: { top_models: [opus] } })?.category).toBe("opus");
  });

  it("does not give the Opus tip below 30 events", () => {
    expect(getBudgetTip({ now, usage: { top_models: [{ ...opus, interactions: 29 }] } })).toBeNull();
  });

  it("requires Opus to be first on the user's top list", () => {
    expect(getBudgetTip({ now, usage: { top_models: [sol, opus] } })).toBeNull();
  });

  it("counts expensive catalog models rather than entire model families", () => {
    const top_models = [
      { model: "gpt-6.2-astra", interactions: 20 },
      { ...sol, interactions: 80 },
    ];
    expect(getBudgetTip({ now, usage: { top_models }, budget: { ...knownBudget, raises: [] } })?.usageSummary).toEqual({
      models: ["gpt"],
      expensiveShare: 20,
      raisesThisMonth: 0,
    });
  });

  it("tips at exactly 20 chat requests and 75 percent in agent mode", () => {
    expect(getBudgetTip({ now, usage: chat })?.category).toBe("ask-mode");
  });

  it.each([false, undefined])("skips the tip with incomplete chat data (%s)", (known) => {
    expect(getBudgetTip({ now, usage: { ...chat, chat_mode_data_known: known } })).toBeNull();
  });

  it("requires at least 20 chat requests", () => {
    expect(getBudgetTip({ now, usage: { ...chat, chat_ask_requests: 1 } })).toBeNull();
  });

  it("requires at least 75 percent agent requests across all chat modes", () => {
    expect(getBudgetTip({ now, usage: { ...chat, chat_ask_requests: 3 } })).toBeNull();
  });

  it("does not turn a missing chat mode count into zero", () => {
    const usage = { ...chat, chat_agent_requests: 16 };
    expect(getBudgetTip({ now, usage: { ...usage, ...JSON.parse('{"chat_custom_requests":null}') } })).toBeNull();
  });

  it("tips at exactly 80 percent on the last full day before midmonth", () => {
    expect(getBudgetTip({ now, budget: knownBudget })?.category).toBe("near-limit");
  });

  it("does not tip below 80 percent", () => {
    expect(getBudgetTip({ now, budget: { ...knownBudget, consumedAmount: 79.99 } })).toBeNull();
  });

  it("does not tip from day 16 in a 31-day month, using Oslo time", () => {
    const after = new Date("2026-01-15T23:00:00Z");
    expect(getBudgetTip({ now: after, budget: knownBudget })).toBeNull();
  });

  it("uses the length of the current month", () => {
    expect(getBudgetTip({ now: new Date("2026-02-14T12:00:00Z"), budget: knownBudget })?.category).toBe("near-limit");
    expect(getBudgetTip({ now: new Date("2026-02-15T12:00:00Z"), budget: knownBudget })).toBeNull();
  });

  it("does not use a fallback limit when the budget is unknown", () => {
    expect(getBudgetTip({ now, budget: { ...knownBudget, budgetKnown: false } })).toBeNull();
  });

  it("does not use an amount when consumption is unknown", () => {
    expect(getBudgetTip({ now, budget: { ...knownBudget, consumedKnown: false } })).toBeNull();
  });

  it("requires a positive budget limit", () => {
    expect(getBudgetTip({ now, budget: { ...knownBudget, budgetAmount: 0 } })).toBeNull();
  });

  it("uses the first matching category in the PRD table", () => {
    const usage = { ...chat, top_models: [opus] };
    expect(getBudgetTip({ now, daily: activity(), usage, budget: knownBudget })?.category).toBe("more-activity");
    expect(getBudgetTip({ now, usage, budget: knownBudget })?.category).toBe("opus");
    expect(getBudgetTip({ now, usage: chat, budget: knownBudget })?.category).toBe("ask-mode");
  });
});
