"use client";

import { BodyShort, Detail, ExpansionCard, Heading, HGrid, ProgressBar, Skeleton, VStack } from "@navikt/ds-react";
import type { AdminRaise } from "@/components/admin-budget";
import { StatCard } from "@/components/admin/stat-card";
import { StatStrip } from "@/components/admin/stat-strip";
import type { Loaded } from "@/lib/budget-raise";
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

function StatValue({ value }: { value?: string | null }) {
  if (value === undefined) return <Skeleton variant="text" width="5rem" />;
  return <BodyShort weight="semibold">{value ?? "Ukjent"}</BodyShort>;
}

export function MonthlyBudgetDetails({
  month,
  gross,
  estimate,
}: {
  month: string;
  gross: number | null | undefined;
  estimate: Pick<CostForecastModel, "model" | "gross_mid_usd"> | null | undefined;
}) {
  const percent =
    gross != null && estimate && estimate.gross_mid_usd > 0 ? (100 * gross) / estimate.gross_mid_usd : null;
  return (
    <ExpansionCard aria-labelledby="forbruk-og-anslag">
      <ExpansionCard.Header>
        <ExpansionCard.Title id="forbruk-og-anslag" as="h2" size="small">
          Forbruk og anslag for måneden
        </ExpansionCard.Title>
      </ExpansionCard.Header>
      <ExpansionCard.Content>
        <HGrid columns={{ xs: 1, sm: 2 }} gap="space-16">
          <StatCard title="Brukt så langt">
            <StatValue value={gross === undefined ? null : gross === null ? "Ikke tilgjengelig" : formatUSD(gross)} />
            {gross === undefined && <Detail textColor="subtle">Kunne ikke hentes</Detail>}
            {percent !== null && (
              <VStack gap="space-4">
                <ProgressBar size="small" value={Math.min(100, percent)} aria-hidden />
                <Detail textColor="subtle">{formatPercent(percent)} av anslaget</Detail>
              </VStack>
            )}
          </StatCard>
          <StatCard title="Anslag ved månedsslutt">
            <StatValue
              value={
                estimate === undefined
                  ? null
                  : estimate === null
                    ? "Ikke nok data ennå"
                    : formatUSD(estimate.gross_mid_usd)
              }
            />
            {estimate === undefined && <Detail textColor="subtle">Kunne ikke hentes</Detail>}
            {estimate && <Detail textColor="subtle">Anslag ({forecastMethodLabel[estimate.model]}).</Detail>}
            {estimate && month.endsWith("-12") && <Detail textColor="subtle">{christmasForecastNote}</Detail>}
          </StatCard>
        </HGrid>
      </ExpansionCard.Content>
    </ExpansionCard>
  );
}

export function AdminBudgetOverview({
  raises,
  pressure,
}: {
  raises?: Loaded<{ raises: AdminRaise[] }>;
  pressure?: BudgetPressure;
}) {
  const rows = raises && "data" in raises ? raises.data.raises : undefined;
  const byPerson = new Map<string, number>();
  let extraBudget = 0;
  for (const row of rows ?? []) {
    const usesRaise = ["pending", "applied", "failed"].includes(row.status);
    byPerson.set(row.githubLogin, (byPerson.get(row.githubLogin) ?? 0) + Number(usesRaise));
    if (row.status === "applied" || row.status === "expired") extraBudget += row.amountUsd;
  }
  const usedByPerson = [...byPerson.values()].filter((n) => n > 0);

  return (
    <VStack as="section" gap="space-16" aria-labelledby="kort-fortalt" aria-busy={!raises}>
      <Heading id="kort-fortalt" level="2" size="medium">
        Kort fortalt
      </Heading>
      <StatStrip>
        <StatCard title="Påfyll i måneden">
          <StatValue value={rows ? formatNumber(rows.length) : raises && null} />
        </StatCard>
        <StatCard title="Personer med påfyll">
          <StatValue value={rows ? formatNumber(byPerson.size) : raises && null} />
        </StatCard>
        <StatCard title="Ekstra budsjett">
          <StatValue value={rows ? formatUSD(extraBudget) : raises && null} />
          <Detail textColor="subtle">Aktive og utløpte påfyll.</Detail>
        </StatCard>
        <StatCard title="Har brukt opp budsjettet">
          <StatValue
            value={pressure?.asOf && pressure.atOrOver != null ? formatNumber(pressure.atOrOver) : null}
          />
          <Detail textColor="subtle">Gjelder hele måneden, uavhengig av de andre filtrene.</Detail>
          {pressure?.asOf && (
            <>
              {pressure.near != null && (
                <Detail textColor="subtle">
                  Fra 80 % til under 100 %: {formatNumber(pressure.near)}
                  {pressure.total != null &&
                    ` av ${formatNumber(pressure.total)} ${pressure.estimated ? "vi har tall for" : "med budsjett"}`}
                  .
                </Detail>
              )}
              <Detail textColor="subtle">
                Data til og med {formatDate(pressure.asOf)}
                {pressure.estimated ? " (anslag)" : ""}.
              </Detail>
            </>
          )}
        </StatCard>
      </StatStrip>
      <VStack as="section" gap="space-8" aria-labelledby="pafyll-fordeling">
        <Heading id="pafyll-fordeling" level="3" size="small">
          Påfyll brukt per person
        </Heading>
        <BodyShort size="small">Aktive påfyll, påfyll som venter og påfyll som feilet, teller mot grensen.</BodyShort>
        {rows ? (
          <HGrid columns={{ xs: 1, sm: 2, lg: 4 }} gap="space-16">
            {[1, 2, 3, 4].map((used) => {
              const people = usedByPerson.filter((n) => Math.min(n, 4) === used).length;
              return (
                <VStack gap="space-4" key={used}>
                  <BodyShort size="small">
                    {used === 4 ? "4 eller flere" : used} påfyll: {formatNumber(people)}{" "}
                    {people === 1 ? "person" : "personer"}
                  </BodyShort>
                  <ProgressBar value={people} valueMax={Math.max(1, usedByPerson.length)} size="small" aria-hidden />
                </VStack>
              );
            })}
          </HGrid>
        ) : (
          <StatValue value={raises && null} />
        )}
      </VStack>
    </VStack>
  );
}
