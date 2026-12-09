"use client";

import {
  BodyShort,
  Button,
  ExpansionCard,
  Heading,
  HGrid,
  ProgressBar,
  Skeleton,
  Table,
  VStack,
} from "@navikt/ds-react";
import type { ReactNode } from "react";
import type { AdminRaise } from "@/components/admin-budget";
import { ChartFigure } from "@/components/charts/chart-figure";
import { EventChart } from "@/components/charts/EventChart";
import { ScrollRegion } from "@/components/scroll-region";
import { benefitLabel } from "@/lib/admin-budget";
import { label, type Loaded } from "@/lib/budget-raise";
import { formatNumber } from "@/lib/format";
import { daysInCalendarMonth } from "@/lib/month-utils";

const osloDate = new Intl.DateTimeFormat("sv-SE", {
  timeZone: "Europe/Oslo",
  year: "numeric",
  month: "2-digit",
  day: "2-digit",
});

export type ReasonKey = "category" | "expectedValue";

function countBy(rows: AdminRaise[], key: ReasonKey) {
  const counts = new Map<string, number>();
  for (const row of rows) counts.set(row[key], (counts.get(row[key]) ?? 0) + 1);
  return [...counts].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0], "nb"));
}

function ReasonBars({
  title,
  rows,
  reason,
  toText,
  selected,
  onPick,
}: {
  title: string;
  rows: AdminRaise[];
  reason: ReasonKey;
  toText: (code: string) => string;
  selected: string;
  onPick: (reason: ReasonKey, value: string) => void;
}) {
  const counts = countBy(rows, reason);
  const max = Math.max(1, ...counts.map(([, n]) => n));
  return (
    <VStack gap="space-8">
      <Heading level="3" size="xsmall">
        {title}
      </Heading>
      {counts.map(([code, count]) => (
        <VStack key={code} gap="space-4">
          <div>
            <Button
              size="xsmall"
              variant="tertiary"
              aria-pressed={selected === code}
              onClick={() => onPick(reason, selected === code ? "" : code)}
            >
              {toText(code)}: {formatNumber(count)}
            </Button>
          </div>
          <ProgressBar size="small" value={count} valueMax={max} aria-hidden />
        </VStack>
      ))}
    </VStack>
  );
}

function CrossTable({ rows }: { rows: AdminRaise[] }) {
  const categories = countBy(rows, "category").map(([c]) => c);
  const benefits = countBy(rows, "expectedValue").map(([b]) => b);
  const count = (c: string, b: string) => rows.filter((r) => r.category === c && r.expectedValue === b).length;
  return (
    <ScrollRegion label="Kategori og forventet nytte">
      <Table size="small">
        <Table.Header>
          <Table.Row>
            <Table.HeaderCell scope="col">Kategori</Table.HeaderCell>
            {benefits.map((b) => (
              <Table.HeaderCell key={b} scope="col" align="right">
                {benefitLabel(b)}
              </Table.HeaderCell>
            ))}
          </Table.Row>
        </Table.Header>
        <Table.Body>
          {categories.map((c) => (
            <Table.Row key={c}>
              <Table.HeaderCell scope="row">{label(c)}</Table.HeaderCell>
              {benefits.map((b) => (
                <Table.DataCell key={b} align="right">
                  {formatNumber(count(c, b))}
                </Table.DataCell>
              ))}
            </Table.Row>
          ))}
        </Table.Body>
      </Table>
    </ScrollRegion>
  );
}

function RaisesPerPerson({ rows }: { rows: AdminRaise[] }) {
  const byPerson = new Map<string, number>();
  for (const row of rows) {
    const usesRaise = ["pending", "applied", "failed"].includes(row.status);
    byPerson.set(row.githubLogin, (byPerson.get(row.githubLogin) ?? 0) + Number(usesRaise));
  }
  const used = [...byPerson.values()].filter((n) => n > 0);
  return (
    <VStack gap="space-8">
      <BodyShort size="small">Aktive påfyll, påfyll som venter og påfyll som feilet, teller mot grensen.</BodyShort>
      <HGrid columns={{ xs: 1, sm: 2, lg: 4 }} gap="space-16">
        {[1, 2, 3, 4].map((n) => {
          const people = used.filter((u) => Math.min(u, 4) === n).length;
          return (
            <VStack gap="space-4" key={n}>
              <BodyShort size="small">
                {n === 4 ? "4 eller flere" : n} påfyll: {formatNumber(people)} {people === 1 ? "person" : "personer"}
              </BodyShort>
              <ProgressBar value={people} valueMax={Math.max(1, used.length)} size="small" aria-hidden />
            </VStack>
          );
        })}
      </HGrid>
    </VStack>
  );
}

function Collapsed({ id, title, children }: { id: string; title: string; children: ReactNode }) {
  return (
    <ExpansionCard aria-labelledby={id} size="small">
      <ExpansionCard.Header>
        <ExpansionCard.Title id={id} as="h3" size="small">
          {title}
        </ExpansionCard.Title>
      </ExpansionCard.Header>
      <ExpansionCard.Content>{children}</ExpansionCard.Content>
    </ExpansionCard>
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

export function AdminBudgetCharts({
  raises,
  month,
  reasonRows,
  selected,
  onPick,
}: {
  raises?: Loaded<{ raises: AdminRaise[] }>;
  month: string;
  reasonRows: Record<ReasonKey, AdminRaise[]>;
  selected: Record<ReasonKey, string>;
  onPick: (reason: ReasonKey, value: string) => void;
}) {
  const rows = raises && "data" in raises ? raises.data.raises : undefined;
  const empty = !raises ? (
    <Skeleton variant="rectangle" height="6rem" />
  ) : (
    <BodyShort>{rows ? "Ingen treff." : "Ukjent"}</BodyShort>
  );
  const withText = rows?.filter((r) => r.hasFreeText).length ?? 0;

  return (
    <>
      <VStack as="section" gap="space-16" aria-labelledby="pafyll-grunn" aria-busy={!raises}>
        <Heading id="pafyll-grunn" level="2" size="medium">
          Hvorfor folk fyller på
        </Heading>
        {rows && (rows.length || reasonRows.category.length || reasonRows.expectedValue.length) ? (
          <>
            <BodyShort size="small">Velg en søyle for å filtrere hele siden.</BodyShort>
            <HGrid columns={{ xs: 1, md: 2 }} gap="space-24">
              <ReasonBars
                title="Kategori"
                rows={reasonRows.category}
                reason="category"
                toText={label}
                selected={selected.category}
                onPick={onPick}
              />
              <ReasonBars
                title="Forventet nytte"
                rows={reasonRows.expectedValue}
                reason="expectedValue"
                toText={benefitLabel}
                selected={selected.expectedValue}
                onPick={onPick}
              />
            </HGrid>
            <BodyShort size="small">
              Påfyll med fritekst: {formatNumber(withText)} av {formatNumber(rows.length)}. Du åpner teksten fra
              tabellen.
            </BodyShort>
            <Collapsed id="pafyll-krysstabell" title="Kategori og forventet nytte sammen">
              <CrossTable rows={rows} />
            </Collapsed>
          </>
        ) : (
          empty
        )}
        <Collapsed id="pafyll-fordeling" title="Påfyll brukt per person">
          {rows ? <RaisesPerPerson rows={rows} /> : <BodyShort>{raises ? "Ukjent" : "Laster …"}</BodyShort>}
        </Collapsed>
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
