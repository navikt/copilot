import { BodyShort, Box, Detail, Heading, HGrid, ProgressBar, Skeleton, VStack } from "@navikt/ds-react";
import type { AdminRaise } from "@/components/admin-budget";
import { ChartFigure } from "@/components/charts/chart-figure";
import { EventChart } from "@/components/charts/EventChart";
import { label, type Loaded } from "@/lib/budget-raise";
import { formatNumber } from "@/lib/format";
import { daysInCalendarMonth } from "@/lib/month-utils";

const osloDate = new Intl.DateTimeFormat("sv-SE", {
  timeZone: "Europe/Oslo",
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
});

function TeamBars({ rows }: { rows: AdminRaise[] }) {
  const peopleByTeam = new Map<string, Set<string>>();
  for (const { teamId, githubLogin } of rows) {
    const people = peopleByTeam.get(teamId) ?? new Set<string>();
    people.add(githubLogin);
    peopleByTeam.set(teamId, people);
  }

  const groups = new Map<string, Map<string, number>>();
  let max = 1;
  for (const { teamId, category, expectedValue } of rows) {
    const team = teamId && (peopleByTeam.get(teamId)?.size ?? 0) >= 5 ? teamId : "";
    const counts = groups.get(team) ?? new Map<string, number>();
    const combination = `${label(category)} · ${label(expectedValue)}`;
    const count = (counts.get(combination) ?? 0) + 1;
    counts.set(combination, count);
    groups.set(team, counts);
    max = Math.max(max, count);
  }
  const teams = [...groups].sort(([a], [b]) => (a && b ? a.localeCompare(b, "nb") : Number(!a) - Number(!b)));

  return (
    <HGrid columns={{ xs: 1, md: 2 }} gap="space-16">
      {teams.map(([team, counts]) => (
        <Box key={team} borderWidth="1" borderColor="neutral-subtle" borderRadius="8" padding="space-16">
          <VStack gap="space-8">
            <Heading level="3" size="small" className="wrap-anywhere">
              {team || "Andre team"}
            </Heading>
            {[...counts]
              .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0], "nb"))
              .map(([combination, count]) => (
                <VStack key={combination} gap="space-4">
                  <BodyShort size="small">
                    {combination}: {formatNumber(count)}
                  </BodyShort>
                  <ProgressBar size="small" value={count} valueMax={max} aria-hidden />
                </VStack>
              ))}
          </VStack>
        </Box>
      ))}
    </HGrid>
  );
}

function DailyTrend({ rows, month }: { rows: AdminRaise[]; month: string }) {
  const today = osloDate.format(new Date());
  const days = today.slice(0, 7) === month ? Number(today.slice(-2)) : daysInCalendarMonth(month);
  const counts = new Map<string, number>();
  for (const { createdAt } of rows) {
    const day = osloDate.format(new Date(createdAt));
    counts.set(day, (counts.get(day) ?? 0) + 1);
  }
  const keys = Array.from({ length: days }, (_, i) => `${month}-${String(i + 1).padStart(2, "0")}`);
  const monthNumber = Number(month.slice(-2));
  const labels = keys.map((_, i) => `${i + 1}.${monthNumber}.`);
  const data = keys.map((day) => counts.get(day) ?? 0);
  const table = labels.map((date, i) => [date, formatNumber(data[i])]);
  return (
    <ChartFigure
      summary={table.map(([date, count]) => `${date}: ${count}`).join("; ")}
      chart={
        <EventChart
          kind="bar"
          keys={keys}
          labels={labels}
          series={[{ label: "Påfyll", data, color: 0 }]}
          unit="count"
        />
      }
      table={[["Dato", "Påfyll"], ...table]}
      tableRegionLabel="Tall for påfyll per dag"
    />
  );
}

export function AdminBudgetCharts({ raises, month }: { raises?: Loaded<{ raises: AdminRaise[] }>; month: string }) {
  const rows = raises && "data" in raises ? raises.data.raises : undefined;
  const empty = !raises ? (
    <Skeleton variant="rectangle" height="6rem" />
  ) : (
    <BodyShort>{rows ? "Ingen treff." : "Ukjent"}</BodyShort>
  );

  return (
    <>
      <VStack as="section" gap="space-16" aria-labelledby="pafyll-team" aria-busy={!raises}>
        <Heading id="pafyll-team" level="2" size="medium">
          Formål og forventet nytte per team
        </Heading>
        <Detail textColor="subtle">
          Team med færre enn fem personer blant treffene og påfyll uten team vises som «Andre team».
        </Detail>
        {rows?.length ? <TeamBars rows={rows} /> : empty}
      </VStack>
      <VStack as="section" gap="space-16" aria-labelledby="pafyll-trend" aria-busy={!raises}>
        <Heading id="pafyll-trend" level="2" size="medium">
          Påfyll per dag
        </Heading>
        {rows?.length ? <DailyTrend rows={rows} month={month} /> : empty}
      </VStack>
    </>
  );
}
