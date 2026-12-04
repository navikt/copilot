import type { Metadata } from "next";
import { BodyLong, BodyShort, VStack } from "@navikt/ds-react";
import ErrorState from "@/components/error-state";
import { InsightPage, InsightSection } from "@/components/insight-page";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { getInactiveSeatReport } from "@/lib/cached-bigquery";

const title = "Ubrukte lisenser";
export const metadata: Metadata = { title, robots: { index: false, follow: false } };

const classes = [
  ["active", "Aktive"],
  ["stale", "Sist aktive før perioden"],
  ["never_used", "Aldri brukt"],
  ["unknown", "Ukjent aktivitet"],
] as const;

const reportDateTime = new Intl.DateTimeFormat("nb-NO", {
  dateStyle: "long",
  timeStyle: "short",
  timeZone: "Europe/Oslo",
});

export default async function InactiveSeatsPage() {
  await requireAdmin();
  const token = await getUserToken();
  const report = token ? await getInactiveSeatReport(token).catch(() => null) : null;
  if (!report) return <ErrorState message="Kunne ikke hente rapporten om ubrukte lisenser." />;

  return (
    <InsightPage
      title={title}
      description={`Rapporten dekker bare GitHub-organisasjonen ${report.coverage.covered.join(", ")}. ${report.coverage.not_covered_note}.`}
      width="prose"
      feedback={false}
      source={
        <details>
          <summary>Slik teller vi lisensene</summary>
          <VStack gap="space-8">
            <BodyLong>
              En lisens er aktiv hvis Copilot-data eller GitHub viser aktivitet i perioden. Der GitHub viser eldre
              aktivitet, står lisensen som sist aktiv før perioden.
            </BodyLong>
            <BodyLong>{report.never_used_note}</BodyLong>
            <BodyLong>
              Nye lisenser, lisenser uten bruker-ID og lisenser som skal avsluttes, har ukjent aktivitet. Disse teller
              ikke som ubrukte.
            </BodyLong>
          </VStack>
        </details>
      }
    >
      <InsightSection id="lisensstatus" title="Aktivitet per lisens">
        <BodyShort>Periode: siste {report.activityWindowDays} dager.</BodyShort>
        <BodyShort>
          Rapport laget <time dateTime={report.generatedAt}>{reportDateTime.format(new Date(report.generatedAt))}</time>
          .
        </BodyShort>
        <VStack as="dl" gap="space-8">
          {classes.map(([key, label]) => (
            <div key={key}>
              <dt>{label}</dt>
              <dd>{report.counts[key].suppressed ? "under 5" : report.counts[key].count}</dd>
            </div>
          ))}
        </VStack>
      </InsightSection>
    </InsightPage>
  );
}
