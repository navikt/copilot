import type { Metadata } from "next";
import { AdminBudget } from "@/components/admin-budget";
import { MonthlyBudgetDetails, type BudgetPressure } from "@/components/admin-budget-overview";
import { InsightPage } from "@/components/insight-page";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { backendRequest } from "@/lib/backend-api";
import { getAdminMonthlyOverview, getCostForecast } from "@/lib/cached-bigquery";
import { headlineForecast } from "@/lib/cost-forecast";
import { previousMonth } from "@/lib/month-utils";

export const metadata: Metadata = {
  title: "Budsjett og påfyll",
  description: "Påfyll av Copilot-budsjettet, for team copilot.",
  robots: { index: false, follow: false },
};

const reportingMonth = new Intl.DateTimeFormat("sv-SE", { timeZone: "Europe/Oslo", year: "numeric", month: "2-digit" });

// Shows GitHub logins and free text, so it is its own page (PRD #3254). The layout is the gate; this call guards it too.
export default async function AdminBudgetPage({
  searchParams,
}: {
  searchParams: Promise<{ month?: string | string[] }>;
}) {
  await requireAdmin();
  const token = await getUserToken();
  const months = [reportingMonth.format(new Date())];
  while (months.length < 12) months.push(previousMonth(months[months.length - 1]));
  const { month: requested } = await searchParams;
  const month = typeof requested === "string" && months.includes(requested) ? requested : months[0];
  const [monthly, forecast, pressure] = token
    ? await Promise.all([
        getAdminMonthlyOverview(Number(month.slice(0, 4)), token, month).catch(() => undefined),
        getCostForecast(token, month).catch(() => undefined),
        backendRequest<BudgetPressure>(`/api/v1/admin/billing/budget-pressure?month=${month}`, token, {
          cache: "no-store",
        }).catch(() => undefined),
      ])
    : [undefined, undefined, undefined];
  const gross = monthly
    ? (monthly.months.find((m) => m.month === month && m.basis === "gross")?.gross_usd ?? null)
    : undefined;
  const estimate = forecast?.month === month ? (headlineForecast(forecast) ?? null) : undefined;
  return (
    <InsightPage
      title="Budsjett og påfyll"
      description="Hvem som har fylt på budsjettet sitt, hva påfyllet skal brukes til og hva det koster."
      collapseSource
      source="Tallene kommer fra Copilot-API-et. Ekstra budsjett summerer beløpene for aktive og utløpte påfyll. Hver gang du åpner en fritekst, lagrer vi at du gjorde det."
    >
      <AdminBudget
        month={month}
        months={months}
        pressure={pressure}
        monthlyDetails={<MonthlyBudgetDetails month={month} gross={gross} estimate={estimate} />}
      />
    </InsightPage>
  );
}
