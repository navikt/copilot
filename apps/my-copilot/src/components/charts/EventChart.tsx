"use client";

import { Button, HStack } from "@navikt/ds-react";
import { useState } from "react";
import { Bar, Line } from "react-chartjs-2";
import { axSeries, commonLineOptions, seriesColor } from "@/lib/chart-utils";
import { formatNumber, formatPercent, formatUSD } from "@/lib/format";
import type { MonthAnnotation } from "@/lib/trends";
import { eventMarkers, withEvents } from "./chart-events";

export interface EventSeries {
  label: string;
  data: (number | null)[];
  /** Index into the series palette. */
  color: number;
  /** Per point, replaces the series label in the tooltip (a merged band, say). */
  pointLabels?: (string | null)[];
  dashed?: boolean;
  /** Starts switched off in the legend; the reader can turn it on. */
  hidden?: boolean;
}

/**
 * Bars (stacked when `stacked`) or lines over categories, with event markers above the plot. Props are plain
 * data so a server component can pass them. Wrap it in ChartFigure for the title, summary and table.
 */
export function EventChart({
  kind,
  keys,
  labels,
  series,
  unit,
  stacked = false,
  max,
  annotations = [],
  "aria-label": ariaLabel,
}: {
  kind: "bar" | "line";
  /** Category keys the annotations refer to, in axis order. */
  keys: string[];
  labels: string[];
  series: EventSeries[];
  unit: "usd" | "pct" | "count";
  stacked?: boolean;
  max?: number;
  annotations?: MonthAnnotation[];
  "aria-label"?: string;
}) {
  const [visibility, setVisibility] = useState(() => new Map<string, boolean>());
  const format = { usd: formatUSD, pct: formatPercent, count: formatNumber }[unit];
  const datasets = series.map((s) => ({
    label: s.label,
    data: s.data,
    borderColor: seriesColor(s.color),
    backgroundColor: seriesColor(s.color, kind === "bar" ? 0.8 : 1),
    borderWidth: kind === "bar" ? 0 : 2,
    pointRadius: kind === "line" ? 3 : 0,
    ...(s.dashed ? { borderDash: [6, 4] } : {}),
    hidden: !(visibility.get(s.label) ?? !s.hidden),
  }));
  const base = {
    ...commonLineOptions,
    scales: {
      x: { ...commonLineOptions.scales.x, stacked },
      y: {
        ...commonLineOptions.scales.y,
        stacked,
        ...(max ? { max } : {}),
        ticks: {
          ...commonLineOptions.scales.y.ticks,
          ...(unit === "count" ? { precision: 0 } : {}),
          callback: (v: string | number) => format(Number(v)),
        },
      },
    },
    plugins: {
      ...commonLineOptions.plugins,
      tooltip: {
        ...commonLineOptions.plugins.tooltip,
        filter: (item: { raw: unknown }) => item.raw != null,
        callbacks: {
          label: (ctx: { datasetIndex: number; dataIndex: number; parsed: { y: number } }) => {
            const s = series[ctx.datasetIndex];
            return ` ${s.pointLabels?.[ctx.dataIndex] ?? s.label}: ${format(ctx.parsed.y)}`;
          },
        },
      },
    },
  };
  const events = withEvents(base, keys, annotations);
  const options = { ...events, plugins: { ...events.plugins, legend: { display: false } } };
  return (
    <div className="flex h-full min-w-0 flex-col">
      <div className="relative min-h-0 flex-1" data-event-plot>
        {kind === "line" ? (
          <Line
            aria-label={ariaLabel}
            data={{ labels, datasets }}
            options={{ ...options, spanGaps: false } as Parameters<typeof Line>[0]["options"]}
            plugins={[eventMarkers<"line">(keys, annotations)]}
          />
        ) : (
          <Bar
            aria-label={ariaLabel}
            data={{ labels, datasets }}
            options={options as Parameters<typeof Bar>[0]["options"]}
            plugins={[eventMarkers<"bar">(keys, annotations)]}
          />
        )}
      </div>
      <HStack justify="center" wrap>
        {datasets.map(({ label, hidden }, index) => (
          <Button
            key={label}
            type="button"
            size="xsmall"
            variant="tertiary"
            data-color="neutral"
            className="min-h-[44px] min-w-[44px] max-w-full whitespace-normal"
            aria-pressed={!hidden}
            icon={
              <span
                aria-hidden
                className="size-2 rounded-full"
                style={{ backgroundColor: `var(--ax-${axSeries[series[index].color % axSeries.length]})` }}
              />
            }
            onClick={() => setVisibility((current) => new Map(current).set(label, hidden))}
          >
            <span className={hidden ? "line-through" : undefined}>{label}</span>
          </Button>
        ))}
      </HStack>
    </div>
  );
}
