import type { Metadata } from "next";
import { Alert, BodyLong, BodyShort, VStack } from "@navikt/ds-react";
import { CountStatCard, StatStrip } from "@/components/admin/stat-strip";
import ErrorState from "@/components/error-state";
import { InsightPage, InsightSection } from "@/components/insight-page";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { getInactiveSeatReport } from "@/lib/cached-bigquery";

const title = "Ubrukte lisenser";
export const metadata: Metadata = { title, robots: { index: false, follow: false } };

const classes = [
  ["active", "Aktive", "Registrert aktivitet i perioden."],
  ["stale", "Sist aktive før perioden", "GitHub viser aktivitet før perioden."],
  ["never_used", "Aldri brukt", "Ingen registrert aktivitet i perioden."],
  ["unknown", "Ukjent aktivitet", "Vi har ikke grunnlag for å si om lisensen er brukt."],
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
  if (!report) return <ErrorState title={title} message="Rapporten er ikke tilgjengelig nå" />;

  return (
    <InsightPage
      title={title}
      description="Aktivitet for tildelte Copilot-lisenser."
      feedback={false}
      collapseSource
      source={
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
      }
    >
      <InsightSection id="kort-fortalt" title="Kort fortalt">
        <BodyLong>
          Rapporten skiller mellom aktivitet i perioden, aktivitet før perioden og ingen registrert aktivitet. Lisenser
          med ukjent aktivitet teller ikke som ubrukte.
        </BodyLong>
        <Alert variant="info">
          Rapporten dekker bare GitHub-organisasjonen {report.coverage.covered.join(", ")}. Andre organisasjoner i
          GitHub Enterprise er ikke med.
        </Alert>
      </InsightSection>
      <InsightSection id="lisensstatus" title="Aktivitet per lisens">
        <BodyShort size="small" textColor="subtle">
          Periode: siste {report.activityWindowDays} dager · Rapport laget{" "}
          <time dateTime={report.generatedAt}>{reportDateTime.format(new Date(report.generatedAt))}</time>.
        </BodyShort>
        <StatStrip variant="rich">
          {classes.map(([key, label, description]) => {
            const { count, suppressed } = report.counts[key];
            return (
              <CountStatCard key={key} label={label} description={description} count={count} suppressed={suppressed} />
            );
          })}
        </StatStrip>
        <BodyShort size="small" textColor="subtle">
          Vi skjuler alle tallene hvis en gruppe har lisenser, men færre enn fem (k ≥ 5).
        </BodyShort>
      </InsightSection>
    </InsightPage>
  );
}
