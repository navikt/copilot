"use client";

import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { BarController, Chart as ChartJS, LineController, type ChartOptions, type Plugin } from "chart.js";
import { Chart } from "react-chartjs-2";
import { VStack } from "@navikt/ds-react";
import { axColor, axSeries, chartBoxClass, commonLineOptions, seriesColor } from "@/lib/chart-utils";
import type { NewsLang } from "@/lib/news";
import type { ArticleChartSpec } from "./article-chart-spec";

ChartJS.register(BarController, LineController);

export function ArticleChart({ spec, lang }: { spec: ArticleChartSpec; lang: NewsLang }) {
  const { type, title, labels, series, unit, source } = spec;
  const chartRef = useRef<ChartJS<"bar" | "line", number[], string> | undefined>(undefined);
  const point = useRef(0);
  const [hidden, setHidden] = useState<number[]>([]);
  const captionId = useId();
  const helpId = useId();

  useEffect(() => {
    const redraw = () => chartRef.current?.update("none");
    const theme = window.matchMedia("(prefers-color-scheme: dark)");
    const observer = new MutationObserver(redraw);
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class", "data-theme"] });
    theme.addEventListener("change", redraw);
    return () => {
      observer.disconnect();
      theme.removeEventListener("change", redraw);
    };
  }, []);

  const withUnit = (value: number) => (unit ? `${value} ${unit}` : String(value));
  const datasets = series.map(({ label, data, color }, index) => ({
    id: index,
    label,
    data,
    backgroundColor: color ?? seriesColor(index, type === "bar" ? 0.8 : 1),
    borderColor: color ?? seriesColor(index),
    hidden: hidden.includes(index),
  }));
  const options: ChartOptions<"bar" | "line"> = {
    ...commonLineOptions,
    animation: false,
    plugins: {
      ...commonLineOptions.plugins,
      legend: { display: false },
      tooltip: {
        ...commonLineOptions.plugins.tooltip,
        titleColor: () => axColor("text-neutral-contrast"),
        bodyColor: () => axColor("text-neutral-contrast"),
        callbacks: {
          label: ({ dataset, parsed }) => (parsed.y === null ? "" : `${dataset.label}: ${withUnit(parsed.y)}`),
        },
      },
    },
  };

  const showPoint = useCallback((index: number | null) => {
    const chart = chartRef.current;
    if (!chart?.tooltip) return;
    const active =
      index === null
        ? []
        : chart.getSortedVisibleDatasetMetas().map(({ index: datasetIndex }) => ({ datasetIndex, index }));
    const first = active[0];
    const position = first
      ? chart.getDatasetMeta(first.datasetIndex).data[first.index].tooltipPosition(false)
      : { x: 0, y: 0 };
    chart.setActiveElements(active);
    chart.tooltip.setActiveElements(active, position);
    chart.render();
  }, []);

  const tooltipDismiss = useMemo<Plugin<"bar" | "line">>(() => {
    const dismiss = (event: KeyboardEvent) => {
      if (event.key === "Escape" && event.target !== chartRef.current?.canvas) showPoint(null);
    };
    const removeListener = () => document.removeEventListener("keydown", dismiss, true);
    return {
      id: "article-tooltip-dismiss",
      afterRender(chart) {
        if (chart.tooltip?.opacity) document.addEventListener("keydown", dismiss, true);
        else removeListener();
      },
      afterDestroy: removeListener,
    };
  }, [showPoint]);

  return (
    <figure className="min-w-0 break-inside-avoid" style={{ marginBlock: "var(--ax-space-16)" }}>
      <VStack gap="space-8">
        <div className={chartBoxClass}>
          <Chart
            ref={chartRef}
            type={type}
            data={{ labels, datasets }}
            datasetIdKey="id"
            options={options}
            plugins={[tooltipDismiss]}
            tabIndex={0}
            aria-labelledby={captionId}
            aria-describedby={helpId}
            onFocus={() => showPoint(point.current)}
            onBlur={() => showPoint(null)}
            onKeyDown={(event) => {
              if (event.key === "Escape") {
                showPoint(null);
                return;
              }
              if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
              event.preventDefault();
              const next = point.current + (event.key === "ArrowLeft" ? -1 : 1);
              point.current = Math.max(0, Math.min(labels.length - 1, next));
              showPoint(point.current);
            }}
          />
        </div>
        {series.length > 1 && (
          <div className="flex flex-wrap justify-center" style={{ gap: "var(--ax-space-8) var(--ax-space-16)" }}>
            {datasets.map(({ id, label, hidden: isHidden, borderColor }) => (
              <label key={id} className="inline-flex items-center text-sm" style={{ gap: "var(--ax-space-4)" }}>
                <input
                  type="checkbox"
                  checked={!isHidden}
                  onChange={() =>
                    setHidden((current) => (isHidden ? current.filter((i) => i !== id) : [...current, id]))
                  }
                />
                <span
                  aria-hidden="true"
                  className="size-2 rounded-full"
                  style={{
                    backgroundColor:
                      typeof borderColor === "string" ? borderColor : `var(--ax-${axSeries[id % axSeries.length]})`,
                  }}
                />
                {label}
              </label>
            ))}
          </div>
        )}
      </VStack>
      <div className="sr-only">
        <div id={helpId}>
          {lang === "en" ? "Use the arrow keys to view values." : "Bruk piltastene for å se verdiene."}
        </div>
        <table aria-labelledby={captionId}>
          <thead>
            <tr>
              <th scope="col">{lang === "en" ? "Category" : "Kategori"}</th>
              {series.map(({ label }, index) => (
                <th scope="col" key={index}>
                  {label}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {labels.map((label, index) => (
              <tr key={index}>
                <th scope="row">{label}</th>
                {series.map(({ data }, seriesIndex) => (
                  <td key={seriesIndex}>{withUnit(data[index])}</td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <figcaption id={captionId} className="text-sm" style={{ marginTop: "var(--ax-space-8)" }}>
        <strong>{title}</strong>
        {source && <div className="text-text-subtle">{source}</div>}
      </figcaption>
    </figure>
  );
}
