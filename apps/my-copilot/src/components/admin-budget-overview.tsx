import { BodyShort, Detail, ProgressBar, VStack } from "@navikt/ds-react";
import { MissingDataAlert, MissingDataNote } from "@/components/admin/missing-data-alert";
import { StatCard } from "@/components/admin/stat-card";
import { StatStrip } from "@/components/admin/stat-strip";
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
const sources = {
  gross: "forbruk hittil",
  forecast: "anslag ved månedsslutt",
  pressure: "tall for budsjettgrensen",
  summary: "påfyll i måneden",
};

function UnknownValue() {
  return (
    <>
      <BodyShort weight="semibold">Ukjent</BodyShort>
      <BodyShort size="small" textColor="subtle">
        Kunne ikke hentes
      </BodyShort>
    </>
  );
}

export function AdminBudgetOverview({
  month,
  gross,
  forecast,
  pressure,
  summary,
  missingTables = [],
}: {
  month: string;
  gross: number | null | undefined;
  forecast: Pick<CostForecastModel, "model" | "gross_mid_usd"> | null | undefined;
  pressure: BudgetPressure | undefined;
  missingTables?: string[];
  summary: AdminRaises["summary"] | undefined;
}) {
  const missing = [
    gross === undefined ? sources.gross : null,
    forecast === undefined ? sources.forecast : null,
    pressure === undefined ? sources.pressure : null,
    summary === undefined ? sources.summary : null,
    ...missingTables,
  ].filter((source) => source !== null);
  const percent =
    gross != null && forecast && forecast.gross_mid_usd > 0 ? (100 * gross) / forecast.gross_mid_usd : null;
  const failed = summary?.byStatus.failed ?? 0;
  return (
    <VStack gap="space-8">
      <MissingDataAlert sources={missing} />
      <StatStrip columns={3}>
        <StatCard title="Brukt så langt" heading="h2">
          {gross === undefined ? (
            <UnknownValue />
          ) : (
            <BodyShort weight="semibold">{gross === null ? unavailable : formatUSD(gross)}</BodyShort>
          )}
          {percent !== null && (
            <>
              <ProgressBar size="small" value={Math.min(100, percent)} aria-hidden />
              <Detail textColor="subtle">{formatPercent(percent)} av anslaget</Detail>
            </>
          )}
        </StatCard>
        <StatCard title="Anslag ved månedsslutt" heading="h2">
          {forecast === undefined ? (
            <UnknownValue />
          ) : (
            <BodyShort weight="semibold">
              {forecast === null ? "Ikke nok data ennå" : formatUSD(forecast.gross_mid_usd)}
            </BodyShort>
          )}
          {forecast && <Detail textColor="subtle">Anslag ({forecastMethodLabel[forecast.model]}).</Detail>}
          {forecast && month.endsWith("-12") && <Detail textColor="subtle">{christmasForecastNote}</Detail>}
        </StatCard>
        <StatCard title="Nær grensen" heading="h2">
          {pressure === undefined ? (
            <UnknownValue />
          ) : pressure.asOf ? (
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
        </StatCard>
      </StatStrip>
      {pressure?.asOf && (
        <Detail textColor="subtle">
          Data til og med {formatDate(pressure.asOf)}
          {pressure.estimated ? " (anslag)" : ""}.
        </Detail>
      )}
      {summary ? (
        <BodyShort size="small">
          Påfyll i {monthFormat.format(new Date(`${month}-01T00:00:00Z`))}: {formatUSD(summary.appliedSumUsd)} ·{" "}
          {formatNumber(summary.appliedUsers)} personer · {formatNumber(summary.byStatus.pending ?? 0)} venter ·{" "}
          <span className={failed > 0 ? "text-[var(--ax-text-danger)]" : undefined}>{formatNumber(failed)} feilet</span>
        </BodyShort>
      ) : (
        <MissingDataNote message="Kunne ikke hente summen for påfyll i måneden." />
      )}
      <Detail textColor="subtle">
        Beløpet og antallet personer gjelder bare aktive og utløpte påfyll. Hver gang du åpner en fritekst, lagrer vi at
        du gjorde det.
      </Detail>
    </VStack>
  );
}
