import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { GoldenRun, GoldenSummary } from "@/lib/golden-baselines";
import { GoldenArticleChart, parseGoldenChart } from "./golden-article-chart";

// Fake numbers: the repo is public.
const run = (suite: GoldenRun["suite"], model: string, passed: number, source = "2099-01-01-test"): GoldenRun => ({
  date: "2099-01-01",
  suite,
  model,
  effort: "low",
  cli_version: "0.0.0",
  n: 4,
  checks: [{ id: "c1", description: "x", passed }],
  credits: { median: 3, mean: 3 },
  wall_seconds: { median: 1 },
  source: `docs/golden-baselines/${source}/${suite}-${model}.txt`,
});
const summary: GoldenSummary = {
  generated: "2099-01-01",
  runs: [run("coding", "model-a", 4), run("coding", "model-b", 2), run("coding", "model-c", 1, "other")],
};

describe("parseGoldenChart", () => {
  it("accepts a valid spec and rejects bad ones", () => {
    expect(parseGoldenChart('{"kind":"pass","title":"T","source":"2099-01-01-test"}')).not.toBeNull();
    expect(parseGoldenChart('{"kind":"cost","title":"T","source":"2099-01-01-test"}')).toBeNull();
    expect(parseGoldenChart('{"kind":"pass","title":"T","source":"../etc"}')).toBeNull();
    expect(parseGoldenChart("not json")).toBeNull();
  });
});

describe("GoldenArticleChart", () => {
  it("shows only runs from the named folder, with the interval in the table", () => {
    render(
      <GoldenArticleChart
        lang="nb"
        summary={summary}
        spec={{ kind: "cost", suite: "coding", title: "Koding", source: "2099-01-01-test" }}
      />
    );
    expect(screen.getByRole("rowheader", { name: "model-a low" })).toBeInTheDocument();
    expect(screen.getByText("50 %")).toBeInTheDocument();
    expect(screen.queryByText(/model-c/)).toBeNull();
  });

  it("renders nothing when the folder has no runs", () => {
    const { container } = render(
      <GoldenArticleChart lang="nb" summary={summary} spec={{ kind: "pass", title: "T", source: "missing" }} />
    );
    expect(container).toBeEmptyDOMElement();
  });
});
