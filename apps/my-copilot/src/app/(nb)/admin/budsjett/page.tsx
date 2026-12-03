import type { Metadata } from "next";
import { Box, VStack } from "@navikt/ds-react";
import { AdminBudget, type AdminRaises } from "@/components/admin-budget";
import { AdminBudgetOverview, type BudgetPressure } from "@/components/admin-budget-overview";
import { PageHero } from "@/components/page-hero";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { backendRequest } from "@/lib/backend-api";
import { getAdminMonthlyOverview, getCostForecast } from "@/lib/cached-bigquery";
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
        getAdminMonthlyOverview(Number(month.slice(0, 4)), token, month).catch(() => null),
        getCostForecast(token, month).catch(() => null),
        backendRequest<BudgetPressure>(`/api/v1/admin/billing/budget-pressure?month=${month}`, token, {
          cache: "no-store",
        }).catch(() => null),
        requestAdminBudget<AdminRaises>(`/raises?month=${month}`, token).catch(() => null),
      ])
    : [null, null, null, null];
  const current = monthly?.months.find((m) => m.month === month && m.basis === "gross");
  return (
    <main id="hovedinnhold" tabIndex={-1}>
      <PageHero
        title="Budsjett og påfyll"
        description="Hvem som har fylt på budsjettet sitt, hva påfyllet skal brukes til og hva det koster."
      />
      <div className="max-w-7xl mx-auto">
        <Box
          paddingBlock={{ xs: "space-16", sm: "space-20", md: "space-24" }}
          paddingInline={{ xs: "space-16", sm: "space-20", md: "space-32", lg: "space-40" }}
        >
          <VStack gap="space-32">
            <AdminBudgetOverview
              month={month}
              gross={current?.gross_usd ?? null}
              forecast={
                forecast?.month === month ? forecast.models.find((m) => m.model === "trend")?.gross_mid_usd : null
              }
              pressure={pressure}
              summary={raises?.summary ?? null}
            />
            <AdminBudget />
          </VStack>
        </Box>
      </div>
    </main>
  );
}
