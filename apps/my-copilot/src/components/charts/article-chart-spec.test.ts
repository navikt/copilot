import { parseArticleChart } from "./article-chart-spec";

const spec = {
  type: "bar",
  title: "Kostnad per måned",
  labels: ["september", "november"],
  series: [{ label: "Kostnad etter rabatt", data: [65000, 82000] }],
};

describe("parseArticleChart", () => {
  it("parses a bar chart without optional fields", () => {
    expect(parseArticleChart(JSON.stringify(spec))).toEqual(spec);
  });

  it("parses a line chart with a unit and source", () => {
    const line = { ...spec, type: "line", unit: "USD", source: "Kilde: Navs egne målinger" };
    expect(parseArticleChart(JSON.stringify(line))).toEqual(line);
  });

  it("rejects fences longer than 20,000 characters, including whitespace", () => {
    const text = JSON.stringify(spec).padEnd(20_000);
    expect(parseArticleChart(text)).toEqual(spec);
    expect(parseArticleChart(`${text} `)).toBeNull();
  });

  it.each([
    { limit: "60 x labels", labels: 60, series: 1, extraLabels: 1, extraSeries: 0 },
    { limit: "8 series", labels: 2, series: 8, extraLabels: 0, extraSeries: 1 },
    { limit: "400 data points", labels: 50, series: 8, extraLabels: 1, extraSeries: 0 },
  ])("rejects charts above $limit", ({ labels, series, extraLabels, extraSeries }) => {
    const chart = (labelCount: number, seriesCount: number) => ({
      ...spec,
      labels: Array.from({ length: labelCount }, (_, index) => `Month ${index + 1}`),
      series: Array.from({ length: seriesCount }, (_, index) => ({
        label: `Series ${index + 1}`,
        data: Array<number>(labelCount).fill(1),
      })),
    });
    const atLimit = chart(labels, series);
    expect(parseArticleChart(JSON.stringify(atLimit))).toEqual(atLimit);
    expect(parseArticleChart(JSON.stringify(chart(labels + extraLabels, series + extraSeries)))).toBeNull();
  });

  it.each(["", " \t\n"])("rejects blank titles and labels: %j", (blank) => {
    expect(parseArticleChart(JSON.stringify({ ...spec, title: blank }))).toBeNull();
    expect(parseArticleChart(JSON.stringify({ ...spec, labels: [spec.labels[0], blank] }))).toBeNull();
    const series = [...spec.series, { ...spec.series[0], label: blank }];
    expect(parseArticleChart(JSON.stringify({ ...spec, series }))).toBeNull();
  });

  it.each([
    "{",
    "null",
    JSON.stringify({ ...spec, type: "pie" }),
    JSON.stringify({ ...spec, title: 12 }),
    JSON.stringify({ ...spec, unit: 12 }),
    JSON.stringify({ ...spec, source: null }),
    JSON.stringify({ ...spec, labels: ["september", 12] }),
    JSON.stringify({ ...spec, labels: [] }),
    JSON.stringify({ ...spec, series: [] }),
    JSON.stringify({ ...spec, series: [null] }),
    JSON.stringify({ ...spec, series: [{ data: [65000, 82000] }] }),
    JSON.stringify({ ...spec, series: [{ label: "Kostnad", data: [65000] }] }),
    JSON.stringify({ ...spec, series: [{ label: "Kostnad", data: [65000, "82000"] }] }),
    JSON.stringify(spec).replace("82000", "1e999"),
  ])("rejects %s", (text) => {
    expect(parseArticleChart(text)).toBeNull();
  });
});
