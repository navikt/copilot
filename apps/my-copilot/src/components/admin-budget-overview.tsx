"use client";

import {
  BodyShort,
  Detail,
  ExpansionCard,
  Heading,
  HGrid,
  Link,
  ProgressBar,
  Skeleton,
  VStack,
} from "@navikt/ds-react";
import type { AdminRaise } from "@/components/admin-budget";
import { StatCard, StatCardDetails, StatCardValue, StatStrip } from "@/components/admin/stat-strip";
import { countsAsExtraBudget } from "@/lib/admin-budget";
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

function StatValue({ value, large }: { value?: string | null; large?: boolean }) {
  if (value === undefined) return <Skeleton variant="text" width="5rem" />;
  if (large) return <StatCardValue size={value === null ? "medium" : "xlarge"}>{value ?? "Ukjent"}</StatCardValue>;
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
        <StatStrip variant="rich" columns={2}>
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
            {estimate && month.endsWith("-12") && (
              <StatCardDetails>
                <Detail textColor="subtle">{christmasForecastNote}</Detail>
              </StatCardDetails>
            )}
          </StatCard>
        </StatStrip>
      </ExpansionCard.Content>
    </ExpansionCard>
  );
}

export function AdminBudgetOverview({
  raises,
  pressure,
  onShowRaises,
}: {
  raises?: Loaded<{ raises: AdminRaise[] }>;
  pressure?: BudgetPressure;
  onShowRaises: (onlyExtraBudget: boolean) => void;
}) {
  const rows = raises && "data" in raises ? raises.data.raises : undefined;
  const byPerson = new Map<string, number>();
  let extraBudget = 0;
  for (const row of rows ?? []) {
    const usesRaise = ["pending", "applied", "failed"].includes(row.status);
    byPerson.set(row.githubLogin, (byPerson.get(row.githubLogin) ?? 0) + Number(usesRaise));
    if (countsAsExtraBudget(row)) extraBudget += row.amountUsd;
  }
  const usedByPerson = [...byPerson.values()].filter((n) => n > 0);

  return (
    <VStack as="section" gap="space-16" aria-labelledby="kort-fortalt" aria-busy={!raises}>
      <Heading id="kort-fortalt" level="2" size="medium">
        Kort fortalt
      </Heading>
      <StatStrip variant="rich">
        <StatCard title="Påfyll i måneden">
          <StatValue large value={rows ? formatNumber(rows.length) : raises && null} />
          <Detail textColor="subtle">Påfyll som passer med filtrene.</Detail>
          {!!rows?.length && (
            <Link href="#pafyll" onClick={() => onShowRaises(false)}>
              Se påfyll
            </Link>
          )}
        </StatCard>
        <StatCard title="Personer med påfyll">
          <StatValue large value={rows ? formatNumber(byPerson.size) : raises && null} />
          <Detail textColor="subtle">Personer telles én gang hver.</Detail>
          {byPerson.size > 0 && (
            <Link href="#pafyll" onClick={() => onShowRaises(false)}>
              Se hvem som har fylt på
            </Link>
          )}
        </StatCard>
        <StatCard title="Ekstra budsjett">
          <StatValue large value={rows ? formatUSD(extraBudget) : raises && null} />
          <Detail textColor="subtle">Summen av aktive og utløpte påfyll.</Detail>
          {extraBudget > 0 && (
            <Link href="#pafyll" onClick={() => onShowRaises(true)}>
              Se aktive og utløpte påfyll
            </Link>
          )}
        </StatCard>
        <StatCard title="Har brukt opp budsjettet">
          <StatValue
            large
            value={pressure?.asOf && pressure.atOrOver != null ? formatNumber(pressure.atOrOver) : null}
          />
          <Detail textColor="subtle">Gjelder hele måneden, uavhengig av de andre filtrene.</Detail>
          {pressure?.asOf && (
            <StatCardDetails>
              {pressure.near != null && (
                <Detail textColor="subtle">
                  Nær grensen: {formatNumber(pressure.near)} {pressure.near === 1 ? "person" : "personer"} har brukt
                  minst 80 % og har fortsatt budsjett igjen.
                </Detail>
              )}
              <Detail textColor="subtle">
                {pressure.total != null &&
                  `${formatNumber(pressure.total)} ${pressure.estimated ? "personer med tilgjengelige tall" : "personer med budsjett"}. `}
                Data til og med {formatDate(pressure.asOf)}
                {pressure.estimated ? " (anslag)" : ""}.
              </Detail>
            </StatCardDetails>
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
