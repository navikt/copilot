import { cloneElement, type ReactElement, type ReactNode } from "react";
import { Heading, VStack } from "@navikt/ds-react";
import { Table, TableBody, TableDataCell, TableHeader, TableHeaderCell, TableRow } from "@navikt/ds-react/Table";
import { chartBoxClass } from "@/lib/chart-utils";
import { ScrollRegion } from "@/components/scroll-region";
import { ResponsiveInsightChart } from "@/components/admin/responsive-insight-chart";
import type { ChartData, ChartOptions } from "chart.js";

/**
 * Chart first, then a text summary, then the numbers in a «Vis tallene» fold. The title is a question
 * the chart answers («Er vi på vei over budsjettet?»); the section heading above stays a plain name.
 * The summary labels the chart for screen readers only; the cards and the chart already say it visually.
 * Leave out `table` when charts sit side by side, and put one NumbersFold under the row instead.
 */
export function ChartFigure({
  title,
  summary,
  chart,
  table,
  tableLabel,
  tableRegionLabel,
  height,
}: {
  /** Leave out when the section heading above already names the chart. */
  title?: string;
  summary: string;
  chart: ReactElement<{ "aria-label"?: string; data?: ChartData; options?: ChartOptions }>;
  /** Canvas height in px for charts that grow with their rows; the default is chartBoxClass. */
  height?: number;
  /** A ready table, or the cells for a plain one: the first row is the header. */
  table?: ReactNode | string[][];
  /** The fold's link text when the table holds more than the chart shows. */
  tableLabel?: string;
  /** Names the table's scroll region when the figure has no title. */
  tableRegionLabel?: string;
}) {
  const labelledChart = cloneElement(chart, { "aria-label": summary });
  const legend = chart.props.options?.plugins?.legend;
  const responsiveLegend = legend && legend.display !== false && chart.props.data;
  return (
    <figure className="min-w-0 break-inside-avoid" style={{ margin: 0 }}>
      <VStack gap="space-8">
        {title && (
          <Heading level="3" size="xsmall">
            {title}
          </Heading>
        )}
        <div
          className={height ? "relative" : chartBoxClass}
          style={height && !responsiveLegend ? { height } : undefined}
          data-chart-frame={height === undefined ? "" : undefined}
        >
          {responsiveLegend ? (
            <ResponsiveInsightChart
              chart={labelledChart as Parameters<typeof ResponsiveInsightChart>[0]["chart"]}
              height={height}
            />
          ) : (
            labelledChart
          )}
        </div>
        <figcaption aria-hidden="true" className="sr-only text-sm print:not-sr-only">
          {summary}
        </figcaption>
        {table !== undefined && (
          <NumbersFold summary={tableLabel} label={title ? `Tabell: tallene bak «${title}»` : tableRegionLabel}>
            {Array.isArray(table) ? <PlainTable rows={table as string[][]} /> : table}
          </NumbersFold>
        )}
      </VStack>
    </figure>
  );
}

/**
 * A plain disclosure link, «Vis tallene» by default, that opens full width with no filled background.
 * Native details/summary: works without JavaScript and is hidden in print, where the chart is enough.
 */
export function NumbersFold({
  summary = "Vis tallene",
  label,
  children,
}: {
  summary?: string;
  /** Names the scroll region around a table. Leave out for prose: no region is added. */
  label?: string;
  children: ReactNode;
}) {
  return (
    <details className="group min-w-0 print:hidden">
      <summary className="cursor-pointer list-none text-(--ax-text-accent) underline underline-offset-4 hover:no-underline [&::-webkit-details-marker]:hidden">
        <span
          aria-hidden
          className="inline-block transition-transform group-open:rotate-90"
          style={{ marginRight: "var(--ax-space-4)" }}
        >
          ›
        </span>
        {summary}
      </summary>
      {label ? (
        <ScrollRegion label={label} className="min-w-0" style={{ marginTop: "var(--ax-space-8)" }}>
          {children}
        </ScrollRegion>
      ) : (
        <div className="min-w-0" style={{ marginTop: "var(--ax-space-8)" }}>
          {children}
        </div>
      )}
    </details>
  );
}

/** First column left, the rest right-aligned numbers; the first row is the header. */
export function PlainTable({ rows: [head, ...rows], scrollLabel }: { rows: string[][]; scrollLabel?: string }) {
  const table = (
    <Table size="small">
      <TableHeader>
        <TableRow>
          {head.map((h, i) => (
            <TableHeaderCell key={h} scope="col" align={i ? "right" : "left"}>
              {h}
            </TableHeaderCell>
          ))}
        </TableRow>
      </TableHeader>
      <TableBody>
        {rows.map((cells) => (
          <TableRow key={cells[0]}>
            {cells.map((c, i) =>
              i ? (
                <TableDataCell key={i} align="right">
                  {c}
                </TableDataCell>
              ) : (
                <TableHeaderCell key={i} scope="row" className="whitespace-nowrap">
                  {c}
                </TableHeaderCell>
              )
            )}
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
  return scrollLabel ? <ScrollRegion label={scrollLabel}>{table}</ScrollRegion> : table;
}
