import { BodyShort, Detail, Link } from "@navikt/ds-react";
import { StatCard } from "@/components/admin/stat-card";
import { StatStrip } from "@/components/admin/stat-strip";
import { loadMonthInsights } from "@/components/cost-anomalies";
import { getCostForecast } from "@/lib/cached-bigquery";
import { forecastMethodLabel, headlineForecast } from "@/lib/cost-forecast";
import { formatDate, formatNumber, formatPercent, formatUSD } from "@/lib/format";
import { monthName } from "@/lib/team-year";
import type { CostForecast, CostForecastModel } from "@/lib/types";

const range = (r: CostForecastModel) =>
  `${formatUSD(r.net_mid_usd)} (${formatUSD(r.net_low_usd)}–${formatUSD(r.net_high_usd)})`;

/** F9: status cards at the top of the admin cost page. Amounts are internal: admin only, never logged. */
export function CostStatusCardsView({
  data,
  insights,
  grossToDate,
}: {
  data: CostForecast;
  insights?: number;
  /** Preliminary list-price usage this month, from the monthly overview. */
  grossToDate?: number | null;
}) {
  const headline = headlineForecast(data);
  const used = data.net_to_date_usd;
  return (
    <>
      <h2 className="sr-only">Status for måneden</h2>
      <StatStrip columns={insights === undefined ? 4 : 5}>
        <StatCard title={`Forbruk hittil i ${monthName(data.month)}`}>
          <BodyShort size="large" weight="semibold">
            {formatUSD(used)}
          </BodyShort>
          <Detail textColor="subtle">
            Anslått fakturert beløp.
            {grossToDate != null && ` Foreløpig forbruk til listepris: ${formatUSD(grossToDate)}.`}
          </Detail>
        </StatCard>
        <StatCard title="Forventet faktura">
          {headline ? (
            <>
              <BodyShort>{range(headline)}</BodyShort>
              <Detail textColor="subtle">Anslag ({forecastMethodLabel[headline.model]}).</Detail>
              <Detail textColor="subtle">Ved månedsslutt. Usikkerhetsområdet dekker omtrent ni av ti utfall.</Detail>
            </>
          ) : (
            <BodyShort>For lite data ennå.</BodyShort>
          )}
        </StatCard>
        <StatCard title="Budsjett i GitHub">
          {data.budget_status === "set" && data.budget_usd ? (
            <>
              <BodyShort size="large" weight="semibold">
                {formatUSD(data.budget_usd)} per måned
              </BodyShort>
              <BodyShort>
                Brukt: {formatUSD(used)} ({formatPercent((used / data.budget_usd) * 100)})
              </BodyShort>
              {headline?.over_budget && <BodyShort weight="semibold">Forventet faktura er over budsjettet.</BodyShort>}
            </>
          ) : (
            <BodyShort>
              {data.budget_status === "missing" ? "Ikke satt budsjett i GitHub." : "Kunne ikke hente budsjettet."}
            </BodyShort>
          )}
        </StatCard>
        <StatCard title="Kreditter i lisensene">
          <BodyShort>
            {data.allowance_used_up
              ? `Brukt opp${data.allowance_run_out_date ? ` ${formatDate(data.allowance_run_out_date)}` : " denne måneden"}.`
              : data.allowance_run_out_date
                ? `Blir brukt opp rundt ${formatDate(data.allowance_run_out_date)}.`
                : "Ikke brukt opp ennå."}
          </BodyShort>
          <Detail textColor="subtle">Kredittene deles av alle i Nav.</Detail>
        </StatCard>
        {insights !== undefined && (
          <StatCard title="Månedsinnsikt">
            <BodyShort size="large" weight="semibold">
              {formatNumber(insights)}
            </BodyShort>
            <Link href="#maanedsinnsikt">Se månedsinnsikten</Link>
          </StatCard>
        )}
      </StatStrip>
    </>
  );
}

export async function CostStatusCards({ token, grossToDate }: { token: string; grossToDate?: number | null }) {
  // The forecast section below shows the error; do not log amounts here.
  const [data, insights] = await Promise.all([
    getCostForecast(token).catch(() => null),
    loadMonthInsights(token).catch(() => undefined),
  ]);
  return data && <CostStatusCardsView data={data} grossToDate={grossToDate} insights={insights?.length} />;
}
