import { ArticleChart } from "@/components/charts/ArticleChart";
import { PassRateChart } from "@/app/(nb)/modeller/pass-rate-chart";
import { formatNumber } from "@/lib/format";
import {
  knownCredits,
  MODEL_SERIES,
  modelName,
  passInterval,
  passRate,
  SUITE_ORDER,
  suiteName,
  type GoldenRun,
  type GoldenSummary,
} from "@/lib/golden-baselines";
import styles from "@/components/admin/admin-responsive.module.css";
import { loadGoldenSummary } from "@/lib/golden-summary-file";
import type { NewsLang } from "@/lib/news";

export interface GoldenChartSpec {
  kind: "pass" | "cost";
  title: string;
  /** Folder under docs/golden-baselines/ whose runs the chart shows. */
  source: string;
  /** Required for kind "cost": one chart per suite. */
  suite?: string;
}

export function parseGoldenChart(text: string): GoldenChartSpec | null {
  try {
    const { kind, title, source, suite } = JSON.parse(text);
    if ((kind !== "pass" && kind !== "cost") || typeof title !== "string" || !title.trim()) return null;
    if (typeof source !== "string" || !/^[a-z0-9][a-z0-9-]*$/.test(source)) return null;
    if (kind === "cost" && typeof suite !== "string") return null;
    return { kind, title, source, suite };
  } catch {
    return null;
  }
}

const label = (run: GoldenRun) => `${modelName(run.model)} ${run.effort}`;
const pct = (share: number) => Math.round(share * 100);

/** Charts an article draws from summary.json, so the numbers are never typed by hand. */
export function GoldenArticleChart({
  spec,
  lang,
  summary = loadGoldenSummary(),
}: {
  spec: GoldenChartSpec;
  lang: NewsLang;
  summary?: GoldenSummary | null;
}) {
  const runs = (summary?.runs ?? []).filter(
    (run) => !run.smoke && run.source.includes(`/golden-baselines/${spec.source}/`)
  );
  // Missing data (the measurement is not merged yet) renders nothing rather than an empty chart.
  if (!runs.length) return null;
  const arms = [...new Set(runs.map(label))];
  // One colour per model in every chart of the article; sorted so it never depends on run order.
  const models = [...new Set(runs.map((run) => modelName(run.model)))].sort();
  const colorOf = (model: string) => MODEL_SERIES[models.indexOf(model) % MODEL_SERIES.length];
  const source = `Kilde: docs/golden-baselines/${spec.source}`;

  if (spec.kind === "pass") {
    const suites = SUITE_ORDER.filter((suite) => runs.some((run) => run.suite === suite));
    return (
      <ArticleChart
        lang={lang}
        spec={{
          type: "bar",
          title: spec.title,
          unit: "%",
          labels: suites.map(suiteName),
          series: arms.map((arm) => {
            const run = runs.find((r) => label(r) === arm)!;
            const model = modelName(run.model);
            // A second effort of the same model keeps its hue, lighter.
            const repeat = arms
              .filter((a) => runs.some((r) => label(r) === a && modelName(r.model) === model))
              .indexOf(arm);
            return {
              label: arm,
              color: colorOf(model) + (repeat > 0 ? "80" : ""),
              data: suites.map((suite) => {
                const run = runs.find((r) => r.suite === suite && label(r) === arm);
                return run ? pct(passRate(run)) : 0;
              }),
            };
          }),
          source,
        }}
      />
    );
  }

  const own = runs.filter((run) => run.suite === spec.suite && knownCredits(run) !== null);
  if (!own.length) return null;
  const points = own.map((run) => ({
    model: modelName(run.model),
    effort: run.effort,
    credits: knownCredits(run)!,
    passPercent: passRate(run) * 100,
    low: passInterval(run)[0] * 100,
    high: passInterval(run)[1] * 100,
    n: run.n,
  }));
  const credits = points.map((p) => p.credits);
  return (
    // .layout gives the chart its height, as on /modeller.
    <div className={styles.layout} style={{ marginBlock: "var(--ax-space-16)" }}>
      <p className="text-sm" style={{ marginBottom: "var(--ax-space-8)" }}>
        <strong>{spec.title}</strong>
      </p>
      <PassRateChart
        title={spec.title}
        models={models}
        points={points}
        ci
        xRange={[Math.min(...credits) / 1.5, Math.max(...credits) * 1.5]}
      />
      <table>
        <caption className="sr-only">{spec.title}</caption>
        <thead>
          <tr>
            <th scope="col">Modell</th>
            <th scope="col">Bestått</th>
            <th scope="col">95 %-intervall</th>
            <th scope="col">Median credits per kjøring</th>
          </tr>
        </thead>
        <tbody>
          {own.map((run, i) => (
            <tr key={label(run)}>
              <th scope="row">{label(run)}</th>
              <td>{pct(passRate(run))} %</td>
              <td>
                {pct(passInterval(run)[0])}–{pct(passInterval(run)[1])} %
              </td>
              <td>{formatNumber(points[i].credits, 1)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
