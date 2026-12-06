import type { Metadata } from "next";
import { Alert, BodyShort, Heading } from "@navikt/ds-react";
import { PeriodPicker, type SearchParams } from "@/components/admin/period-picker";
import { StatCard } from "@/components/admin/stat-card";
import { StatStrip } from "@/components/admin/stat-strip";
import { Table, TableBody, TableDataCell, TableHeader, TableHeaderCell, TableRow } from "@/components/aksel-table";
import { ChartFigure } from "@/components/charts/chart-figure";
import { EventChart } from "@/components/charts/EventChart";
import ErrorState from "@/components/error-state";
import { InsightPage, InsightSection } from "@/components/insight-page";
import { ScrollRegion } from "@/components/scroll-region";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { backendRequest } from "@/lib/backend-api";
import { isToolFeedback } from "@/lib/feedback-details";
import { formatNumber, formatShare } from "@/lib/format";
import { previousMonth } from "@/lib/month-utils";
import { NEWS_REACTIONS } from "@/lib/news-reactions";
import { monthLabel } from "@/lib/trends";
import { FeedbackTable, type FeedbackRow } from "./feedback-table";
import { FeedbackDetailsList, type DetailRow } from "./feedback-details-list";

const title = "Tilbakemeldinger";
export const metadata: Metadata = { title, robots: { index: false, follow: false } };

const reportingMonth = new Intl.DateTimeFormat("sv-SE", { timeZone: "Europe/Oslo", year: "numeric", month: "2-digit" });
// Matches retentionCutoff in apps/copilot-api/internal/feedback/retention.go.
const retainedMonthCount = 12;

type MonthlyFeedback = {
  month: string;
  rows: FeedbackRow[];
};

async function readMonth(month: string, token: string) {
  const reply = await backendRequest<MonthlyFeedback>(`/api/v1/admin/feedback?month=${month}`, token, {
    cache: "no-store",
  });
  if (reply.month !== month) throw new Error("Unexpected feedback month");

  let useful = 0;
  let notUseful = 0;
  const rows: FeedbackRow[] = [];
  const reactions = new Map<string, Map<string, number>>();
  for (const row of reply.rows) {
    if (row.useful == null || row.notUseful == null) throw new Error("Incomplete feedback counts");
    if (row.item.startsWith("reaction:")) {
      const counts = reactions.get(row.page) ?? new Map<string, number>();
      counts.set(row.item, row.useful);
      reactions.set(row.page, counts);
      continue;
    }
    rows.push(row);
    useful += row.useful;
    notUseful += row.notUseful;
  }
  const total = useful + notUseful;
  const share = total > 0 ? useful / total : null;
  const shareLabel = share === null ? "–" : formatShare(share);
  return { rows, reactions, useful, notUseful, share, shareLabel };
}

export default async function FeedbackPage({ searchParams }: { searchParams: Promise<SearchParams> }) {
  await requireAdmin();
  const token = await getUserToken();
  if (!token) return <ErrorState title={title} message="Tilbakemeldingene er ikke tilgjengelige nå" />;

  const months = [reportingMonth.format(new Date())];
  while (months.length < retainedMonthCount) months.push(previousMonth(months[months.length - 1]));
  const trendMonths = months.slice(0, 6);
  const reports = new Map(trendMonths.map((month) => [month, readMonth(month, token).catch(() => null)]));
  const params = await searchParams;
  const requested = params.month;
  const toolsOnly = params.innhold === "verktoy";
  const selected = typeof requested === "string" && months.includes(requested) ? requested : months[0];
  const [report, trend, details] = await Promise.all([
    reports.get(selected) ?? readMonth(selected, token).catch(() => null),
    Promise.all(trendMonths.reverse().map(async (month) => ({ month, report: await reports.get(month) }))),
    backendRequest<DetailRow[]>(`/api/v1/admin/feedback/entries?month=${selected}`, token, { cache: "no-store" })
      .then((rows) => (Array.isArray(rows) ? rows : null))
      .catch(() => null),
  ]);
  const trendRows = trend.map(({ month, report }) => [
    monthLabel(month),
    report?.shareLabel ?? "Kunne ikke hente tall",
  ]);
  const rows = toolsOnly ? report?.rows.filter(isToolFeedback) : report?.rows;
  const detailRows = toolsOnly ? details?.filter(isToolFeedback) : details;

  return (
    <InsightPage
      title={title}
      description="Svar på om sider, tips og verktøy var nyttige, og reaksjoner på nyhetsartikler."
      feedback={false}
      collapseSource
      source="Copilot-API-et teller anonyme ja- og nei-svar og reaksjoner per måned. Nøkkeltall og trend viser ja- og nei-svar."
    >
      <InsightSection id="kort-fortalt" title="Kort fortalt">
        <PeriodPicker
          action="/admin/tilbakemeldinger"
          name="month"
          label="Måned"
          value={selected}
          options={months.map((month) => ({ value: month, label: monthLabel(month) }))}
          searchParams={params}
          submitLabel="Vis måned"
        />
        {report ? (
          <>
            <BodyShort>Nøkkeltall for {monthLabel(selected)}.</BodyShort>
            <StatStrip columns={3}>
              {[
                ["Nyttig", formatNumber(report.useful)],
                ["Ikke nyttig", formatNumber(report.notUseful)],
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
        <BodyShort>For inneværende måned vises svarene som har kommet inn hittil.</BodyShort>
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
      <InsightSection id="per-side" title="Tilbakemeldinger per side og innhold">
        <PeriodPicker
          action="/admin/tilbakemeldinger"
          name="innhold"
          label="Vis svar og fritekst for"
          value={toolsOnly ? "verktoy" : "alle"}
          options={[
            { value: "alle", label: "Alt innhold" },
            { value: "verktoy", label: "Verktøy" },
          ]}
          searchParams={params}
          submitLabel="Filtrer"
        />
        <BodyShort>Svar i {monthLabel(selected)}.</BodyShort>
        {!rows ? (
          <Alert variant="warning">Kunne ikke hente svarene for valgt måned.</Alert>
        ) : rows.length ? (
          <FeedbackTable rows={rows} />
        ) : (
          <BodyShort>Ingen svar for dette utvalget.</BodyShort>
        )}
      </InsightSection>
      <InsightSection id="fritekst" title="Fritekst og bruksoppsummeringer">
        <BodyShort>Svar i {monthLabel(selected)}. Hver åpning av et svar blir logget.</BodyShort>
        {details === null ? (
          <Alert variant="warning">Kunne ikke hente listen over svar.</Alert>
        ) : detailRows?.length ? (
          <FeedbackDetailsList key={`${selected}:${toolsOnly}`} rows={detailRows} />
        ) : (
          <BodyShort>
            {toolsOnly
              ? "Ingen fritekstsvar om verktøy denne måneden."
              : "Ingen svar med fritekst eller bruksoppsummering denne måneden."}
          </BodyShort>
        )}
      </InsightSection>
      {report && (
        <InsightSection id="reaksjoner" title="Reaksjoner per nyhetsartikkel">
          <BodyShort>Reaksjoner i {monthLabel(selected)}.</BodyShort>
          {report.reactions.size ? (
            <ScrollRegion label="Antall reaksjoner per nyhetsartikkel">
              <Table size="small">
                <TableHeader>
                  <TableRow>
                    <TableHeaderCell scope="col">Artikkel</TableHeaderCell>
                    {NEWS_REACTIONS.map(({ key, emoji, nb }) => (
                      <TableHeaderCell key={key} scope="col" align="right">
                        <span aria-hidden="true">{emoji}</span> {nb}
                      </TableHeaderCell>
                    ))}
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {[...report.reactions].map(([page, counts]) => (
                    <TableRow key={page}>
                      <TableHeaderCell scope="row">{page}</TableHeaderCell>
                      {NEWS_REACTIONS.map(({ key }) => (
                        <TableDataCell key={key} align="right">
                          {formatNumber(counts.get(`reaction:${key}`) ?? 0)}
                        </TableDataCell>
                      ))}
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </ScrollRegion>
          ) : (
            <BodyShort>Ingen reaksjoner denne måneden.</BodyShort>
          )}
        </InsightSection>
      )}
    </InsightPage>
  );
}
