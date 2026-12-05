"use client";

import { Table, type SortState } from "@navikt/ds-react";
import { useState } from "react";
import { ScrollRegion } from "@/components/scroll-region";
import { formatNumber, formatPercent } from "@/lib/format";

export type FeedbackRow = {
  page: string;
  item: string;
  counts: { useful: number; notUseful: number; usefulPct: number } | null;
};

const budgetTipCategories = new Map([
  ["more-activity", "Økt Copilot-bruk"],
  ["opus", "Modellvalg"],
  ["ask-mode", "Spørremodus"],
  ["near-limit", "Nær budsjettgrensen"],
]);

function describeItem(page: string, item: string) {
  if (item.startsWith("tip:")) {
    const tip = /^tip:([^:]+):([^:]+)$/.exec(item);
    return {
      label: "Tips",
      category: tip?.[1].replace(/[-_]/g, " ") ?? "",
      variant: tip?.[2].replace(/[-_]/g, " ") ?? "",
    };
  }
  const category = page === "/min-side/budsjett" ? budgetTipCategories.get(item) : undefined;
  if (category) return { label: "Tips", category, variant: "" };
  return { label: item || "–", category: "–", variant: "–" };
}

export function FeedbackTable({ rows }: { rows: FeedbackRow[] }) {
  const [sort, setSort] = useState<SortState>({ orderBy: "page", direction: "ascending" });
  const sorted = rows
    .map((row) => ({ ...row, ...describeItem(row.page, row.item) }))
    .sort((a, b) => {
      const order =
        sort.orderBy === "item"
          ? a.label.localeCompare(b.label, "nb-NO") || a.page.localeCompare(b.page, "nb-NO")
          : a.page.localeCompare(b.page, "nb-NO") || a.item.localeCompare(b.item, "nb-NO");
      return sort.direction === "ascending" ? order : -order;
    });

  return (
    <ScrollRegion label="Sorterbare tilbakemeldinger">
      <Table
        size="small"
        sort={sort}
        onSortChange={(orderBy) =>
          setSort({
            orderBy,
            direction: sort.orderBy === orderBy && sort.direction === "ascending" ? "descending" : "ascending",
          })
        }
      >
        <Table.Header>
          <Table.Row>
            <Table.ColumnHeader sortKey="page" sortable>
              Side
            </Table.ColumnHeader>
            <Table.ColumnHeader sortKey="item" sortable>
              Innhold
            </Table.ColumnHeader>
            <Table.HeaderCell scope="col">Kategori</Table.HeaderCell>
            <Table.HeaderCell scope="col">Variant</Table.HeaderCell>
            <Table.HeaderCell scope="col" align="right">
              Nyttig
            </Table.HeaderCell>
            <Table.HeaderCell scope="col" align="right">
              Ikke nyttig
            </Table.HeaderCell>
            <Table.HeaderCell scope="col" align="right">
              Andel nyttige svar
            </Table.HeaderCell>
          </Table.Row>
        </Table.Header>
        <Table.Body>
          {sorted.map(({ page, item, counts, label, category, variant }) => (
            <Table.Row key={JSON.stringify([page, item])}>
              <Table.HeaderCell scope="row">{page}</Table.HeaderCell>
              <Table.DataCell>{label}</Table.DataCell>
              <Table.DataCell>{category}</Table.DataCell>
              <Table.DataCell>{variant}</Table.DataCell>
              <Table.DataCell align="right">{counts ? formatNumber(counts.useful) : "Skjult"}</Table.DataCell>
              <Table.DataCell align="right">{counts ? formatNumber(counts.notUseful) : "Skjult"}</Table.DataCell>
              <Table.DataCell align="right">{counts ? formatPercent(counts.usefulPct) : "Skjult"}</Table.DataCell>
            </Table.Row>
          ))}
        </Table.Body>
      </Table>
    </ScrollRegion>
  );
}
