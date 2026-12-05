import type { ModelFamily } from "@/lib/model-family";

export const MAX_FEEDBACK_TEXT = 1000;

export type FeedbackUsageSummary = {
  models: ModelFamily[];
  expensiveShare: number;
  raisesThisMonth: number;
};

export type FeedbackDetails = {
  freeText?: string;
  usageSummary?: FeedbackUsageSummary;
};
