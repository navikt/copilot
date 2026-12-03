import { act, fireEvent, render, screen } from "@testing-library/react";
import { useImperativeHandle, type ComponentPropsWithoutRef, type Ref } from "react";
import { ArticleChart } from "./ArticleChart";

const chart = {
  getSortedVisibleDatasetMetas: () => [{ index: 0 }],
  getDatasetMeta: () => ({ data: [{ tooltipPosition: () => ({ x: 10, y: 20 }) }] }),
  setActiveElements: vi.fn(),
  tooltip: { setActiveElements: vi.fn() },
  render: vi.fn(),
};

vi.mock("react-chartjs-2", () => ({
  Chart: ({
    ref,
    tabIndex,
    onFocus,
    onBlur,
    onKeyDown,
  }: ComponentPropsWithoutRef<"canvas"> & { ref: Ref<typeof chart> }) => {
    useImperativeHandle(ref, () => chart);
    return <canvas role="img" tabIndex={tabIndex} onFocus={onFocus} onBlur={onBlur} onKeyDown={onKeyDown} />;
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
