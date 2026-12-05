import type { Metadata } from "next";
import { Alert, BodyShort, Button, Heading, HStack, Select } from "@navikt/ds-react";
import { StatCard } from "@/components/admin/stat-card";
import { StatStrip } from "@/components/admin/stat-strip";
import { ChartFigure } from "@/components/charts/chart-figure";
import { EventChart } from "@/components/charts/EventChart";
import ErrorState from "@/components/error-state";
import { InsightPage, InsightSection } from "@/components/insight-page";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { backendRequest } from "@/lib/backend-api";
import { formatNumber, formatShare } from "@/lib/format";
import { previousMonth } from "@/lib/month-utils";
import { monthLabel } from "@/lib/trends";
import { FeedbackTable, type FeedbackRow } from "./feedback-table";

const title = "Tilbakemeldinger";
export const metadata: Metadata = { title, robots: { index: false, follow: false } };

const reportingMonth = new Intl.DateTimeFormat("sv-SE", { timeZone: "Europe/Oslo", year: "numeric", month: "2-digit" });

type MonthlyFeedback = {
  month: string;
  rows: {
    page: string;
    item: string;
    tooFew: boolean;
    useful: number | null;
    notUseful: number | null;
    usefulPct: number | null;
  }[];
};

async function readMonth(month: string, token: string) {
  const reply = await backendRequest<MonthlyFeedback>(`/api/v1/admin/feedback?month=${month}`, token, {
    cache: "no-store",
  });
  if (reply.month !== month) throw new Error("Unexpected feedback month");

  let useful = 0;
  let notUseful = 0;
  const rows: FeedbackRow[] = reply.rows.map((row) => {
    const { page, item, tooFew } = row;
    if (tooFew !== false || row.useful == null || row.notUseful == null || row.usefulPct == null) {
      return { page, item, counts: null };
    }
    useful += row.useful;
    notUseful += row.notUseful;
    return { page, item, counts: { useful: row.useful, notUseful: row.notUseful, usefulPct: row.usefulPct } };
  });
  const total = useful + notUseful;
  const share = total > 0 ? useful / total : null;
  const hidden = share === null && rows.length > 0;
  const shareLabel = share === null ? (hidden ? "Skjult" : "Ingen svar") : formatShare(share);
  return { rows, useful, notUseful, share, hidden, shareLabel };
}

export default async function FeedbackPage({ searchParams }: { searchParams: Promise<{ month?: string | string[] }> }) {
  await requireAdmin();
  const token = await getUserToken();
  if (!token) return <ErrorState title={title} message="Tilbakemeldingene er ikke tilgjengelige nå" />;

  const months = [reportingMonth.format(new Date())];
  while (months.length < 6) months.push(previousMonth(months[months.length - 1]));
  const { month: requested } = await searchParams;
  const selected = typeof requested === "string" && months.includes(requested) ? requested : months[0];
  const reports = await Promise.all(months.map((month) => readMonth(month, token).catch(() => null)));
  const report = reports[months.indexOf(selected)];
  const trend = months.map((month, i) => ({ month, report: reports[i] })).reverse();
  const trendRows = trend.map(({ month, report }) => [
    monthLabel(month),
    report?.shareLabel ?? "Kunne ikke hente tall",
  ]);

  return (
    <InsightPage
      title={title}
      description="Svar på om sider og tips var nyttige."
      feedback={false}
      collapseSource
      source="Copilot-API-et teller anonyme ja- og nei-svar per måned, side og innhold. Rader med færre enn fem svar vises som «Skjult». Nøkkeltall og trend bygger bare på synlige rader."
    >
      <InsightSection id="kort-fortalt" title="Kort fortalt">
        <form method="get" action="/admin/tilbakemeldinger">
          <HStack gap="space-8" align="end">
            <Select label="Måned" name="month" defaultValue={selected}>
              {months.map((month) => (
                <option key={month} value={month}>
                  {monthLabel(month)}
                </option>
              ))}
            </Select>
            <Button type="submit" variant="secondary">
              Vis måned
            </Button>
          </HStack>
        </form>
        {report ? (
          <>
            <BodyShort>Nøkkeltall for synlige rader i {monthLabel(selected)}.</BodyShort>
            <StatStrip columns={3}>
              {[
                ["Nyttig", report.hidden ? "Skjult" : formatNumber(report.useful)],
                ["Ikke nyttig", report.hidden ? "Skjult" : formatNumber(report.notUseful)],
                ["Andel nyttige svar", report.shareLabel],
              ].map(([label, value]) => (
                <StatCard key={label} title={label}>
                  <Heading as="p" size="large">
                    {value}
                  </Heading>
                </StatCard>
              ))}
            </StatStrip>
          </>
        ) : (
          <Alert variant="warning">Kunne ikke hente tilbakemeldingene for valgt måned.</Alert>
        )}
      </InsightSection>
      <InsightSection id="trend" title="Andel nyttige svar per måned">
        <BodyShort>Andelen bygger på synlige rader. Inneværende måned viser svar hittil.</BodyShort>
        <ChartFigure
          summary={trendRows.map(([month, value]) => `${month}: ${value}.`).join(" ")}
          chart={
            <EventChart
              kind="line"
              keys={trend.map(({ month }) => month)}
              labels={trendRows.map(([month]) => month)}
              series={[
                {
                  label: "Andel nyttige svar",
                  data: trend.map(({ report }) => (report?.share == null ? null : report.share * 100)),
                  color: 0,
                },
              ]}
              unit="pct"
              max={100}
            />
          }
          table={[["Måned", "Andel nyttige svar"], ...trendRows]}
          tableRegionLabel="Tall for andel nyttige svar per måned"
        />
      </InsightSection>
      {report && (
        <InsightSection id="per-side" title="Tilbakemeldinger per side og innhold">
          <BodyShort>Svar i {monthLabel(selected)}. Vi skjuler tallene i rader med færre enn fem svar.</BodyShort>
          {report.rows.length ? <FeedbackTable rows={report.rows} /> : <BodyShort>Ingen svar denne måneden.</BodyShort>}
        </InsightSection>
      )}
    </InsightPage>
  );
}
