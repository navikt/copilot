/**
 * Backend data fetchers for Copilot analytics.
 *
 * Caching is owned entirely by the backend (copilot-api has a 1 h in-memory
 * cache). These functions are thin proxies — they do NOT add a second BFF
 * cache layer. The "cached-bigquery" file name is kept for now to avoid a
 * large import-path churn while this file is the subject of a rename refactor.
 */
import { cache } from "react";
import { backendRequest } from "./backend-api";
import type {
  VolumeMonth,
  AdoptionData,
  CohortRetention,
  UserSegments,
  CopilotPRMonth,
  CreditsPerUserMonth,
  AdoptionSummary,
  CustomizationDetail,
  CustomizationUsage,
  EnterpriseMetrics,
  LanguageAdoption,
  BillingModelDailyCost,
  CostForecast,
  MonthlyTrend,
  StalenessSummary,
  TeamAdoptionOverview,
  TeamGrossOverview,
  TeamNetOverview,
  TeamYearOverview,
  AdminMonthlyOverview,
  SpendBands,
  ActiveUsersMonth,
  BudgetDay,
  HighConsumerMonth,
  AdoptionCohortWeek,
  BillingMonthlyTrend,
  BillingModelBreakdown,
  DailySummary,
  DailyCredits,
  UsageDistribution,
  RepositoryUsage,
  ClientUsage,
  EditorUsage,
  NavPilotTelemetry,
} from "./types";

function getErrorMessage(label: string, err: unknown): string {
  const message = err instanceof Error ? err.message : String(err);
  console.error(`[copilot-data] ${label} failed:`, err);
  return message;
}

async function fetchNullable<T>(
  label: string,
  fetcher: () => Promise<T>
): Promise<{ data: T | null; error: string | null }> {
  try {
    const data = await fetcher();
    return { data, error: null };
  } catch (err) {
    return { data: null, error: getErrorMessage(label, err) };
  }
}

async function fetchWithFallback<T>(
  label: string,
  fallback: T,
  fetcher: () => Promise<T>
): Promise<{ data: T; error: string | null }> {
  try {
    const data = await fetcher();
    return { data, error: null };
  } catch (err) {
    return { data: fallback, error: getErrorMessage(label, err) };
  }
}

export async function getCopilotUsageMetrics(token: string): Promise<{
  usage: EnterpriseMetrics[] | null;
  error: string | null;
}> {
  const result = await fetchNullable("getCopilotUsageMetrics", () =>
    backendRequest<EnterpriseMetrics[]>("/api/v1/copilot/usage/metrics", token)
  );
  return { usage: result.data, error: result.error };
}

export async function getAdoptionData(token: string): Promise<{
  data: AdoptionData | null;
  error: string | null;
}> {
  return fetchNullable("getAdoptionData", async () => {
    const [summary, teams, languages, customizationDetails] = await Promise.all([
      backendRequest<AdoptionSummary>("/api/v1/copilot/adoption/summary", token),
      backendRequest<TeamAdoptionOverview>("/api/v1/copilot/adoption/teams", token),
      backendRequest<LanguageAdoption[]>("/api/v1/copilot/adoption/languages", token),
      backendRequest<CustomizationDetail[]>("/api/v1/copilot/customizations/details", token),
    ]);

    return { summary, teams, languages, customizationDetails };
  });
}

export async function getCustomizationUsage(token: string): Promise<{
  usage: CustomizationUsage[];
  error: string | null;
}> {
  const result = await fetchWithFallback("getCustomizationUsage", [] as CustomizationUsage[], () =>
    backendRequest<CustomizationUsage[]>("/api/v1/copilot/customizations/usage", token)
  );
  return { usage: result.data, error: result.error };
}

export async function getStalenessData(token: string): Promise<{
  data: StalenessSummary | null;
  error: string | null;
}> {
  return fetchNullable("getStalenessData", () =>
    backendRequest<StalenessSummary>("/api/v1/copilot/adoption/staleness", token)
  );
}

export async function getTeamGrossOverview(month: string, token: string): Promise<TeamGrossOverview> {
  return backendRequest<TeamGrossOverview>(
    `/api/v1/copilot/usage/team-gross?month=${encodeURIComponent(month)}`,
    token,
    { cache: "no-store" }
  );
}

export async function getTeamNetOverview(month: string, token: string): Promise<TeamNetOverview | null> {
  return backendRequest<TeamNetOverview | null>(
    `/api/v1/copilot/usage/team-net?month=${encodeURIComponent(month)}`,
    token
  );
}

export async function getTeamYearOverview(team: string, year: number, token: string): Promise<TeamYearOverview> {
  return backendRequest<TeamYearOverview>(
    `/api/v1/copilot/usage/team-year?team=${encodeURIComponent(team)}&year=${year}`,
    token
  );
}

// react cache(): streamed sections of one render share a single request, not a second BFF cache.
export const getAdminMonthlyOverview = cache(
  (year: number, token: string, month?: string): Promise<AdminMonthlyOverview> =>
    backendRequest<AdminMonthlyOverview>(
      `/api/v1/admin/billing/monthly?year=${year}${month ? `&month=${encodeURIComponent(month)}` : ""}`,
      token
    )
);

type SeatCount = { count: number | null; suppressed: boolean };

type InactiveSeatReport = {
  org: string;
  generatedAt: string;
  activityWindowDays: number;
  counts: Record<"active" | "stale" | "never_used" | "unknown" | "total", SeatCount>;
  never_used_note: string;
  coverage: { covered: string[]; not_covered_note: string };
};

export function getInactiveSeatReport(token: string): Promise<InactiveSeatReport> {
  return backendRequest<InactiveSeatReport>("/api/v1/admin/seats/inactive", token, { cache: "no-store" });
}

export async function getSpendBands(token: string): Promise<SpendBands> {
  return backendRequest<SpendBands>("/api/v1/copilot/usage/spend-bands", token);
}

export const getCostForecast = cache((token: string, month?: string): Promise<CostForecast> =>
  backendRequest<CostForecast>(`/api/v1/admin/billing/cost-forecast${month ? `?month=${month}` : ""}`, token)
);

/** Admin only: copilot-api answers 404 to everyone else. */
export async function getAdminActiveUsers(token: string): Promise<ActiveUsersMonth[]> {
  return backendRequest<ActiveUsersMonth[]>("/api/v1/admin/billing/active-users", token);
}

/** Admin only: copilot-api answers 404 to everyone else. */
export async function getAdminVolume(year: number, token: string): Promise<VolumeMonth[]> {
  return backendRequest<VolumeMonth[]>(`/api/v1/admin/billing/volume?year=${year}`, token);
}

/** Admin only: copilot-api answers 404 to everyone else. */
export async function getAdminHighConsumers(token: string): Promise<HighConsumerMonth[]> {
  return backendRequest<HighConsumerMonth[]>("/api/v1/admin/billing/high-consumers", token);
}

/** Admin only: copilot-api answers 404 to everyone else. */
export async function getAdminBudgetDays(token: string): Promise<BudgetDay[]> {
  return backendRequest<BudgetDay[]>("/api/v1/admin/billing/budget-days", token);
}

export async function getMyTeams(token: string): Promise<string[]> {
  return backendRequest<string[]>("/api/v1/copilot/usage/my-teams", token);
}

export async function getRepositoryUsage(token: string): Promise<{
  repositories: RepositoryUsage[];
  error: string | null;
}> {
  const result = await fetchWithFallback("getRepositoryUsage", [] as RepositoryUsage[], () =>
    backendRequest<RepositoryUsage[]>("/api/v1/copilot/usage/repositories", token)
  );
  return { repositories: result.data, error: result.error };
}

export async function getClientUsage(token: string): Promise<{ clients: ClientUsage[]; error: string | null }> {
  const result = await fetchWithFallback("getClientUsage", [] as ClientUsage[], () =>
    backendRequest<ClientUsage[]>("/api/v1/copilot/usage/clients", token)
  );
  return { clients: result.data, error: result.error };
}

export async function getEditorUsage(token: string): Promise<{ editors: EditorUsage[]; error: string | null }> {
  const result = await fetchWithFallback("getEditorUsage", [] as EditorUsage[], () =>
    backendRequest<EditorUsage[]>("/api/v1/copilot/usage/editors", token)
  );
  return { editors: result.data, error: result.error };
}

export async function getUserDailyCredits(
  username: string,
  token: string,
  days?: number
): Promise<{ credits: DailyCredits[]; error: string | null }> {
  const query = days ? `?days=${days}` : "";
  const result = await fetchWithFallback("getUserDailyCredits", [] as DailyCredits[], () =>
    backendRequest<DailyCredits[]>(
      `/api/v1/copilot/usage/user/${encodeURIComponent(username)}/daily-credits${query}`,
      token
    )
  );
  return { credits: result.data, error: result.error };
}

export async function getMonthlyTrends(token: string): Promise<{
  trends: MonthlyTrend[];
  error: string | null;
}> {
  const result = await fetchWithFallback("getMonthlyTrends", [] as MonthlyTrend[], () =>
    backendRequest<MonthlyTrend[]>("/api/v1/copilot/usage/trends", token)
  );
  return { trends: result.data, error: result.error };
}

export async function getAdoptionCohorts(token: string): Promise<{
  cohorts: AdoptionCohortWeek[];
  error: string | null;
}> {
  const result = await fetchWithFallback("getAdoptionCohorts", [] as AdoptionCohortWeek[], () =>
    backendRequest<AdoptionCohortWeek[]>("/api/v1/copilot/adoption/cohorts", token)
  );
  return { cohorts: result.data, error: result.error };
}

export async function getBillingModelDaily(
  token: string,
  month?: string
): Promise<{
  usage: BillingModelDailyCost[];
  error: string | null;
}> {
  const query = month ? `?month=${encodeURIComponent(month)}` : "";
  const result = await fetchNullable("getBillingModelDaily", () =>
    backendRequest<BillingModelDailyCost[] | null>(`/api/v1/copilot/billing/model-daily${query}`, token)
  );
  return { usage: Array.isArray(result.data) ? result.data : [], error: result.error };
}

export async function getBillingMonthlyTrend(
  token: string,
  months?: number
): Promise<{
  trend: BillingMonthlyTrend[];
  error: string | null;
}> {
  const query = months ? `?months=${months}` : "";
  const result = await fetchWithFallback("getBillingMonthlyTrend", [] as BillingMonthlyTrend[], () =>
    backendRequest<BillingMonthlyTrend[]>(`/api/v1/copilot/billing/monthly-trend${query}`, token)
  );
  return { trend: result.data, error: result.error };
}

export async function getBillingModelBreakdown(
  token: string,
  months?: number
): Promise<{
  breakdown: BillingModelBreakdown[];
  error: string | null;
}> {
  const query = months ? `?months=${months}` : "";
  const result = await fetchWithFallback("getBillingModelBreakdown", [] as BillingModelBreakdown[], () =>
    backendRequest<BillingModelBreakdown[]>(`/api/v1/copilot/billing/model-breakdown${query}`, token)
  );
  return { breakdown: result.data, error: result.error };
}

export async function getCreditsPerUserMonthly(token: string): Promise<{
  months: CreditsPerUserMonth[];
  error: string | null;
}> {
  const result = await fetchWithFallback("getCreditsPerUserMonthly", [] as CreditsPerUserMonth[], () =>
    backendRequest<CreditsPerUserMonth[]>("/api/v1/copilot/usage/credits-per-user", token)
  );
  return { months: result.data, error: result.error };
}

export async function getCopilotPRsMonthly(token: string): Promise<{
  months: CopilotPRMonth[];
  error: string | null;
}> {
  const result = await fetchWithFallback("getCopilotPRsMonthly", [] as CopilotPRMonth[], () =>
    backendRequest<CopilotPRMonth[]>("/api/v1/copilot/usage/copilot-prs", token)
  );
  return { months: result.data, error: result.error };
}

export async function getCohortRetention(token: string): Promise<{
  cohorts: CohortRetention[];
  error: string | null;
}> {
  const result = await fetchWithFallback("getCohortRetention", [] as CohortRetention[], () =>
    backendRequest<CohortRetention[]>("/api/v1/copilot/usage/cohort-retention", token)
  );
  return { cohorts: result.data, error: result.error };
}

export async function getUserSegments(token: string): Promise<{
  segments: UserSegments | null;
  error: string | null;
}> {
  const result = await fetchNullable("getUserSegments", () =>
    backendRequest<UserSegments>("/api/v1/copilot/usage/segments", token)
  );
  return { segments: result.data, error: result.error };
}

export async function getDailySummary(token: string): Promise<{
  summary: DailySummary | null;
  error: string | null;
}> {
  const result = await fetchNullable("getDailySummary", () =>
    backendRequest<DailySummary>("/api/v1/copilot/usage/daily-summary", token)
  );
  return { summary: result.data, error: result.error };
}

export async function getUsageDistribution(
  token: string,
  month?: string
): Promise<{
  distribution: UsageDistribution | null;
  error: string | null;
}> {
  const query = month ? `?month=${encodeURIComponent(month)}` : "";
  const result = await fetchNullable("getUsageDistribution", () =>
    backendRequest<UsageDistribution>(`/api/v1/copilot/usage/distribution${query}`, token)
  );
  return { distribution: result.data, error: result.error };
}

export async function getNavPilotTelemetry(token: string): Promise<{
  telemetry: NavPilotTelemetry | null;
  error: string | null;
}> {
  const result = await fetchNullable("getNavPilotTelemetry", () =>
    backendRequest<NavPilotTelemetry>("/api/v1/copilot/mimir/telemetry", token)
  );
  return { telemetry: result.data, error: result.error };
}
