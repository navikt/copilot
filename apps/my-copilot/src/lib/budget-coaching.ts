import type { Budget } from "./budget-raise";
import type { FeedbackUsageSummary } from "./feedback-details";
import { modelFamily } from "./model-family";
import { isExpensiveModel } from "./model-policy";
import { getOsloDate } from "./model-pricing-helpers";
import type { DailyCredits, UserMetricsSummary } from "./types";

type TipCategory = "more-activity" | "opus" | "ask-mode" | "near-limit";

export type BudgetTip = { category: TipCategory; usageSummary?: FeedbackUsageSummary };

interface CoachingInput {
  daily?: readonly ActivityDay[];
  usage?: Partial<
    Pick<
      UserMetricsSummary,
      | "top_models"
      | "chat_agent_requests"
      | "chat_ask_requests"
      | "chat_edit_requests"
      | "chat_plan_requests"
      | "chat_custom_requests"
      | "chat_mode_data_known"
    >
  >;
  budget?: Pick<Budget, "budgetAmount" | "consumedAmount" | "budgetKnown" | "consumedKnown" | "raises">;
  now: Date;
}

type ActivityDay = Pick<DailyCredits, "day" | "credits" | "interactions" | "reported" | "activity_data_known">;

const daysPerPeriod = 7;
const millisecondsPerDay = 86_400_000;

function hasMoreActivity(daily: readonly ActivityDay[]) {
  const lastReport = daily.reduce((last, row) => (row.reported === true && row.day > last ? row.day : last), "");
  const lastDay = Date.parse(`${lastReport}T00:00:00Z`);
  if (!Number.isFinite(lastDay)) return false;

  const byDay = new Map(daily.map((row) => [row.day, row]));
  const recent = { interactions: 0, credits: 0 };
  const previous = { interactions: 0, credits: 0 };
  for (let offset = 0; offset < 2 * daysPerPeriod; offset++) {
    const day = new Date(lastDay - offset * millisecondsPerDay).toISOString().slice(0, 10);
    const row = byDay.get(day);
    if (row?.reported !== true || row.activity_data_known !== true) return false;

    const period = offset < daysPerPeriod ? recent : previous;
    period.credits += row.credits;
    period.interactions += row.interactions;
  }

  if (previous.interactions < 30 || previous.credits <= 0) return false;
  const recentRate = recent.credits * previous.interactions;
  const previousRate = previous.credits * recent.interactions;
  return (
    recent.interactions * 100 >= previous.interactions * 130 &&
    recentRate * 100 >= previousRate * 85 &&
    recentRate * 100 <= previousRate * 115
  );
}

function tipCategory({ daily, usage, budget, now }: CoachingInput): TipCategory | null {
  if (Array.isArray(daily) && hasMoreActivity(daily)) return "more-activity";

  const topModel = usage?.top_models?.[0];
  if (topModel && /\bopus\b/i.test(topModel.model) && topModel.interactions >= 30) return "opus";

  if (usage?.chat_mode_data_known === true) {
    const counts = [
      usage.chat_agent_requests,
      usage.chat_ask_requests,
      usage.chat_edit_requests,
      usage.chat_plan_requests,
      usage.chat_custom_requests,
    ];
    if (counts.every((count) => typeof count === "number")) {
      const [agent] = counts;
      const chat = counts.reduce((total, count) => total + count, 0);
      if (chat >= 20 && agent * 100 >= chat * 75) return "ask-mode";
    }
  }

  if (
    budget?.budgetKnown === true &&
    budget.consumedKnown === true &&
    budget.budgetAmount > 0 &&
    (budget.consumedAmount ?? NaN) >= budget.budgetAmount * 0.8
  ) {
    const [year, month, day] = getOsloDate(now).split("-").map(Number);
    const daysInMonth = new Date(Date.UTC(year, month, 0)).getUTCDate();
    if (day * 2 <= daysInMonth) return "near-limit";
  }

  return null;
}

export function getBudgetTip(input: CoachingInput): BudgetTip | null {
  const category = tipCategory(input);
  if (!category) return null;

  const raises = input.budget?.raises;
  const usedModels = input.usage?.top_models?.filter(({ interactions }) => interactions > 0);
  if (!raises || !usedModels?.length) return { category };

  const models = new Set<FeedbackUsageSummary["models"][number]>();
  let total = 0;
  let expensive = 0;
  for (const { model, interactions } of usedModels) {
    const family = modelFamily(model);
    models.add(family);
    total += interactions;
    if (isExpensiveModel(model)) expensive += interactions;
  }

  return {
    category,
    usageSummary: {
      models: [...models].sort(),
      expensiveShare: Math.round((expensive / total) * 10) * 10,
      raisesThisMonth: raises.filter(({ status }) => status === "applied").length,
    },
  };
}
