import { BodyShort, Detail, Heading, HGrid, ProgressBar, Skeleton, VStack } from "@navikt/ds-react";
import type { AdminRaise } from "@/components/admin-budget";
import { StatCard } from "@/components/admin/stat-card";
import { StatStrip } from "@/components/admin/stat-strip";
import type { Loaded } from "@/lib/budget-raise";
import { formatDate, formatNumber, formatUSD } from "@/lib/format";

export interface BudgetPressure {
  asOf: string | null;
  atOrOver: number | null;
  estimated: boolean;
}

function StatValue({ value }: { value?: string | null }) {
  if (value === undefined) return <Skeleton variant="text" width="5rem" />;
  return <BodyShort weight="semibold">{value ?? "Ukjent"}</BodyShort>;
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
            value={pressure?.asOf ? (pressure.atOrOver === null ? "Under 5" : formatNumber(pressure.atOrOver)) : null}
          />
          <Detail textColor="subtle">Gjelder hele måneden, uavhengig av de andre filtrene.</Detail>
          {pressure?.asOf && (
            <Detail textColor="subtle">
              Data til og med {formatDate(pressure.asOf)}
              {pressure.estimated ? " (anslag)" : ""}.
            </Detail>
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
