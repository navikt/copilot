"use client";

import type { Chart, ChartData, ChartOptions, Plugin } from "chart.js";
import { cloneElement, useEffect, useMemo, useRef, useState, type ReactElement, type Ref } from "react";
import { ChartWithLegend } from "@/components/charts/chart-with-legend";

type CanvasChart = ReactElement<{
  data: ChartData;
  options: ChartOptions;
  plugins?: Plugin[];
  ref?: Ref<Chart>;
}>;

export function ResponsiveInsightChart({ chart, height }: { chart: CanvasChart; height?: number }) {
  const wrapper = useRef<HTMLDivElement>(null);
  const [mobile, setMobile] = useState(false);

  useEffect(() => {
    if (!wrapper.current?.closest("[data-responsive-insight]")) return;
    const narrow = window.matchMedia("screen and (width < 768px)");
    const update = () => setMobile(narrow.matches);
    update();
    narrow.addEventListener("change", update);
    return () => narrow.removeEventListener("change", update);
  }, []);

  return (
    <div className="relative size-full" style={{ height: mobile ? undefined : height }} ref={wrapper}>
      {mobile ? <MobileChart chart={chart} height={height} /> : chart}
    </div>
  );
}

function MobileChart({ chart, height }: { chart: CanvasChart; height?: number }) {
  const instance = useRef<Chart | null>(null);
  const [legend, setLegend] = useState<{ index: number; label: string; color: string | number; hidden: boolean }[]>([]);
  const legendPlugin = useMemo<Plugin>(
    () => ({
      id: "insightLegend",
      afterUpdate(current) {
        const items = (current.legend?.legendItems ?? []).flatMap(({ datasetIndex, text, fillStyle, hidden }) =>
          datasetIndex === undefined || !text
            ? []
            : [
                {
                  index: datasetIndex,
                  label: text,
                  color: typeof fillStyle === "string" ? fillStyle : datasetIndex,
                  hidden: !!hidden,
                },
              ]
        );
        setLegend((previous) => (JSON.stringify(previous) === JSON.stringify(items) ? previous : items));
      },
    }),
    []
  );
  return (
    <ChartWithLegend
      items={legend}
      plotHeight={height}
      onToggle={(label, isHidden) => {
        const current = instance.current;
        const index = legend.find((item) => item.label === label)?.index;
        if (!current || index === undefined) return;
        current.setDatasetVisibility(index, isHidden);
        current.update();
      }}
    >
      {cloneElement(chart, {
        ref: instance,
        plugins: [...(chart.props.plugins ?? []), legendPlugin],
        options: {
          ...chart.props.options,
          plugins: {
            ...chart.props.options.plugins,
            legend: { ...chart.props.options.plugins?.legend, display: false },
          },
        },
      })}
    </ChartWithLegend>
  );
}
