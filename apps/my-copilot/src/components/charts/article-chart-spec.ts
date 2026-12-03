export interface ArticleChartSpec {
  type: "bar" | "line";
  title: string;
  unit?: string;
  labels: string[];
  series: { label: string; data: number[] }[];
  source?: string;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

export function parseArticleChart(text: string): ArticleChartSpec | null {
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    return null;
  }

  if (!isRecord(value)) return null;
  const { type, title, labels, series, unit, source } = value;
  if (
    (type !== "bar" && type !== "line") ||
    typeof title !== "string" ||
    (unit !== undefined && typeof unit !== "string") ||
    (source !== undefined && typeof source !== "string") ||
    !Array.isArray(labels) ||
    !labels.length ||
    !labels.every((label) => typeof label === "string") ||
    !Array.isArray(series) ||
    !series.length
  ) {
    return null;
  }

  const datasets: ArticleChartSpec["series"] = [];
  for (const entry of series as unknown[]) {
    if (!isRecord(entry)) return null;
    const { label, data } = entry;
    if (
      typeof label !== "string" ||
      !Array.isArray(data) ||
      data.length !== labels.length ||
      !data.every(Number.isFinite)
    ) {
      return null;
    }
    datasets.push({ label, data });
  }

  return { type, title, labels, series: datasets, unit, source };
}
