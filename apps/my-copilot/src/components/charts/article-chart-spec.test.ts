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
