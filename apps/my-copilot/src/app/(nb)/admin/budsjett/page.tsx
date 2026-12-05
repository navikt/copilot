import type { Metadata } from "next";
import { BodyLong } from "@navikt/ds-react";
import { AdminBudget, type AdminRaises } from "@/components/admin-budget";
import { AdminBudgetOverview, type BudgetPressure } from "@/components/admin-budget-overview";
import { InsightPage, InsightSection } from "@/components/insight-page";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { backendRequest } from "@/lib/backend-api";
import { getAdminMonthlyOverview, getCostForecast } from "@/lib/cached-bigquery";
import { headlineForecast } from "@/lib/cost-forecast";
import { requestAdminBudget } from "@/app/api/admin/budget/proxy";

export const metadata: Metadata = {
  title: "Budsjett og påfyll",
  description: "Påfyll av Copilot-budsjettet, for team copilot.",
  robots: { index: false, follow: false },
};

const reportingMonth = new Intl.DateTimeFormat("sv-SE", { timeZone: "Europe/Oslo", year: "numeric", month: "2-digit" });

// Shows GitHub logins and free text, so it is its own page (PRD #3254). The layout is the gate; this call guards it too.
export default async function AdminBudgetPage() {
  await requireAdmin();
  const token = await getUserToken();
  const month = reportingMonth.format(new Date());
  const [monthly, forecast, pressure, raises] = token
    ? await Promise.all([
        getAdminMonthlyOverview(Number(month.slice(0, 4)), token, month).catch(() => undefined),
        getCostForecast(token, month).catch(() => undefined),
        backendRequest<BudgetPressure>(`/api/v1/admin/billing/budget-pressure?month=${month}`, token, {
          cache: "no-store",
        }).catch(() => undefined),
        requestAdminBudget<AdminRaises>(`/raises?month=${month}`, token).catch(() => undefined),
      ])
    : [undefined, undefined, undefined, undefined];
  const current = monthly?.months.find((m) => m.month === month && m.basis === "gross");
  return (
    <InsightPage
      title="Budsjett og påfyll"
      description="Hvem som har fylt på budsjettet sitt, hva påfyllet skal brukes til og hva det koster."
      collapseSource
      source="Forbruk, prognose og tall for budsjettgrensene kommer fra copilot-api. Beløpet for påfyll summerer påfyll som er gjennomført i måneden."
    >
      <InsightSection id="kort-fortalt" title="Kort fortalt">
        <BodyLong>Her ser du forbruk hittil, hvor mange som nærmer seg budsjettgrensen, og påfyll per person.</BodyLong>
      </InsightSection>
      <AdminBudgetOverview
        month={month}
        gross={monthly ? (current?.gross_usd ?? null) : undefined}
        forecast={forecast?.month === month ? (headlineForecast(forecast) ?? null) : undefined}
        pressure={pressure}
        summary={raises?.summary}
      />
      <AdminBudget />
    </InsightPage>
  );
}
