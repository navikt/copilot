import { act, fireEvent, render, screen } from "@testing-library/react";
import type { Chart as ChartJS, Plugin, TooltipModel } from "chart.js";
import { useEffect, useImperativeHandle, type ComponentPropsWithoutRef, type Ref } from "react";
import { ArticleChart } from "./ArticleChart";

const chart = {
  canvas: null as HTMLCanvasElement | null,
  getSortedVisibleDatasetMetas: () => [{ index: 0 }],
  getDatasetMeta: () => ({ data: [{ tooltipPosition: () => ({ x: 10, y: 20 }) }] }),
  setActiveElements: vi.fn(),
  tooltip: {
    opacity: 0,
    setActiveElements: vi.fn<TooltipModel<"bar" | "line">["setActiveElements"]>((active) => {
      chart.tooltip.opacity = active.length ? 1 : 0;
    }),
  },
  render: vi.fn(),
};

vi.mock("react-chartjs-2", () => ({
  Chart: ({
    ref,
    tabIndex,
    onFocus,
    onBlur,
    onKeyDown,
    plugins = [],
  }: ComponentPropsWithoutRef<"canvas"> & { ref: Ref<typeof chart>; plugins?: Plugin<"bar" | "line">[] }) => {
    useImperativeHandle(ref, () => chart);
    useEffect(() => {
      const instance = chart as unknown as ChartJS<"bar" | "line">;
      chart.render.mockImplementation(() => {
        for (const plugin of plugins) plugin.afterRender?.(instance, {}, {});
      });
      return () => {
        for (const plugin of plugins) plugin.afterDestroy?.(instance, {}, {});
      };
    }, [plugins]);
    return (
      <canvas
        ref={(canvas) => {
          chart.canvas = canvas;
        }}
        role="img"
        tabIndex={tabIndex}
        onFocus={onFocus}
        onBlur={onBlur}
        onKeyDown={onKeyDown}
        onMouseMove={() => {
          chart.tooltip.setActiveElements([{ datasetIndex: 0, index: 0 }], { x: 10, y: 20 });
          chart.render();
        }}
      />
    );
  },
}));

it("dismisses the tooltip on Escape and keeps focus on the chart", () => {
  render(
    <ArticleChart
      lang="en"
      spec={{ type: "bar", title: "Cost", labels: ["November"], series: [{ label: "Cost", data: [82000] }] }}
    />
  );
  const canvas = screen.getByRole("img");
  act(() => canvas.focus());
  expect(chart.tooltip.setActiveElements).toHaveBeenLastCalledWith([{ datasetIndex: 0, index: 0 }], { x: 10, y: 20 });

  fireEvent.keyDown(canvas, { key: "Escape" });

  expect(chart.tooltip.setActiveElements).toHaveBeenLastCalledWith([], { x: 0, y: 0 });
  expect(canvas).toHaveFocus();
});

it("dismisses a hovered tooltip on Escape and keeps focus on another control", () => {
  render(
    <>
      <button>Other control</button>
      <ArticleChart
        lang="en"
        spec={{ type: "bar", title: "Cost", labels: ["November"], series: [{ label: "Cost", data: [82000] }] }}
      />
    </>
  );
  const button = screen.getByRole("button", { name: "Other control" });
  act(() => button.focus());
  fireEvent.mouseMove(screen.getByRole("img"));
  expect(chart.tooltip.opacity).toBe(1);

  fireEvent.keyDown(button, { key: "Escape" });

  expect(chart.tooltip.opacity).toBe(0);
  expect(button).toHaveFocus();
});
