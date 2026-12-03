import { BodyShort, Detail, HGrid, ProgressBar, VStack } from "@navikt/ds-react";
import { CostStatusCard } from "@/components/cost-status-cards";
import type { AdminRaises } from "@/components/admin-budget";
import { christmasForecastNote, forecastMethodLabel } from "@/lib/cost-forecast";
import { formatDate, formatNumber, formatPercent, formatUSD } from "@/lib/format";
import type { CostForecastModel } from "@/lib/types";

export interface BudgetPressure {
  asOf: string | null;
  total: number | null;
  near: number | null;
  atOrOver: number | null;
  estimated: boolean;
}

const unavailable = "Ikke tilgjengelig";
const count = (value: number | null) => (value === null ? "under 5" : formatNumber(value));
const monthFormat = new Intl.DateTimeFormat("nb-NO", { month: "long", year: "numeric", timeZone: "UTC" });

export function AdminBudgetOverview({
  month,
  gross,
  forecast,
  pressure,
  summary,
}: {
  month: string;
  gross: number | null;
  forecast: Pick<CostForecastModel, "model" | "gross_mid_usd"> | null | undefined;
  pressure: BudgetPressure | null;
  summary: AdminRaises["summary"] | null;
}) {
  const percent =
    gross !== null && forecast && forecast.gross_mid_usd > 0 ? (100 * gross) / forecast.gross_mid_usd : null;
  const failed = summary?.byStatus.failed ?? 0;
  return (
    <VStack gap="space-8">
      <HGrid columns={3} gap={{ xs: "space-4", sm: "space-8" }}>
        <CostStatusCard title="Brukt så langt" heading="h2">
          <BodyShort weight="semibold">{gross === null ? unavailable : formatUSD(gross)}</BodyShort>
          {percent !== null && (
            <>
              <ProgressBar size="small" value={Math.min(100, percent)} aria-hidden />
              <Detail textColor="subtle">{formatPercent(percent)} av anslaget</Detail>
            </>
          )}
        </CostStatusCard>
        <CostStatusCard title="Anslag ved månedsslutt" heading="h2">
          <BodyShort weight="semibold">
            {forecast === null
              ? unavailable
              : forecast === undefined
                ? "Ikke nok data ennå"
                : formatUSD(forecast.gross_mid_usd)}
          </BodyShort>
          {forecast && <Detail textColor="subtle">Anslag ({forecastMethodLabel[forecast.model]}).</Detail>}
          {forecast && month.endsWith("-12") && <Detail textColor="subtle">{christmasForecastNote}</Detail>}
        </CostStatusCard>
        <CostStatusCard title="Nær grensen" heading="h2">
          {pressure?.asOf ? (
            <>
              <BodyShort weight="semibold">
                {count(pressure.near)} fra 80 % til under 100 % · {count(pressure.atOrOver)} har brukt opp
              </BodyShort>
              {pressure.total !== null && (
                <Detail textColor="subtle">
                  av {formatNumber(pressure.total)} {pressure.estimated ? "vi har tall for" : "med budsjett"}
                </Detail>
              )}
            </>
          ) : (
            <BodyShort>{unavailable}</BodyShort>
          )}
        </CostStatusCard>
      </HGrid>
      {pressure?.asOf && (
        <Detail textColor="subtle">
          Data til og med {formatDate(pressure.asOf)}
          {pressure.estimated ? " (anslag)" : ""}.
        </Detail>
      )}
      <BodyShort size="small">
        Påfyll i {monthFormat.format(new Date(`${month}-01T00:00:00Z`))}:{" "}
        {summary ? (
          <>
            {formatUSD(summary.appliedSumUsd)} · {formatNumber(summary.appliedUsers)} personer ·{" "}
            {formatNumber(summary.byStatus.pending ?? 0)} venter ·{" "}
            <span className={failed > 0 ? "text-[var(--ax-text-danger)]" : undefined}>
              {formatNumber(failed)} feilet
            </span>
          </>
        ) : (
          unavailable
        )}
      </BodyShort>
      <Detail textColor="subtle">
        Beløpet og antallet personer gjelder bare aktive og utløpte påfyll. Hver gang du åpner en fritekst, lagrer vi at
        du gjorde det.
      </Detail>
    </VStack>
  );
}
