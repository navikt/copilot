import type { ModelFamily } from "@/lib/model-family";

export const MAX_FEEDBACK_TEXT = 1000;
export const TOOL_FEEDBACK_PAGE = "/verktoy";

export type ToolVotes = { useful: number; notUseful: number };
export type ToolTotals = Record<string, ToolVotes>;

export function isToolFeedback({ page, item }: { page: string; item: string }) {
  return page === TOOL_FEEDBACK_PAGE && /^(agent|skill|instruction):.+$/.test(item);
}

export type FeedbackUsageSummary = {
  models: ModelFamily[];
  expensiveShare: number;
  raisesThisMonth: number;
};

export type FeedbackDetails = {
  freeText?: string;
  usageSummary?: FeedbackUsageSummary;
};
