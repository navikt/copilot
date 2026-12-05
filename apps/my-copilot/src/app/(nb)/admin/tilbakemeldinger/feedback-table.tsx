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

export function FeedbackTable({ rows }: { rows: FeedbackRow[] }) {
  const [sort, setSort] = useState<SortState>({ orderBy: "page", direction: "ascending" });
  const sorted = rows.toSorted((a, b) => {
    const order =
      sort.orderBy === "item"
        ? a.item.localeCompare(b.item, "nb-NO") || a.page.localeCompare(b.page, "nb-NO")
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
          {sorted.map(({ page, item, counts }) => {
            const tip = /^tip:([^:]+):([^:]+)$/.exec(item);
            return (
              <Table.Row key={JSON.stringify([page, item])}>
                <Table.HeaderCell scope="row">{page}</Table.HeaderCell>
                <Table.DataCell>{tip ? "Tips" : item || "–"}</Table.DataCell>
                <Table.DataCell>{tip ? tip[1].replace(/[-_]/g, " ") : "–"}</Table.DataCell>
                <Table.DataCell>{tip ? tip[2].replace(/[-_]/g, " ") : "–"}</Table.DataCell>
                <Table.DataCell align="right">{counts ? formatNumber(counts.useful) : "Skjult"}</Table.DataCell>
                <Table.DataCell align="right">{counts ? formatNumber(counts.notUseful) : "Skjult"}</Table.DataCell>
                <Table.DataCell align="right">{counts ? formatPercent(counts.usefulPct) : "Skjult"}</Table.DataCell>
              </Table.Row>
            );
          })}
        </Table.Body>
      </Table>
    </ScrollRegion>
  );
}
