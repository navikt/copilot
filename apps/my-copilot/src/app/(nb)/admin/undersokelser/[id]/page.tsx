import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { Alert, BodyShort, Button, Heading, HStack, Link, Tag } from "@navikt/ds-react";
import { StatCard } from "@/components/admin/stat-card";
import { StatStrip } from "@/components/admin/stat-strip";
import { InsightPage, InsightSection } from "@/components/insight-page";
import ErrorState from "@/components/error-state";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { formatDate, formatNumber } from "@/lib/format";
import { getSurveyPreview, getSurveyResults, UNDER_FIVE } from "@/lib/survey";
import { DocumentTitle, PrintButton } from "@/components/report-controls";
import { PrintHeader } from "../print-header";
import { SurveyQuestions } from "../survey-questions";

export const metadata: Metadata = {
  title: "Resultater",
  description: "Resultater fra en brukerundersøkelse.",
  robots: { index: false, follow: false },
};

export default async function SurveyResultsPage({ params }: { params: Promise<{ id: string }> }) {
  await requireAdmin();
  const { id } = await params;
  if (!/^[a-z0-9-]{1,64}$/.test(id)) notFound();
  const token = await getUserToken();
  if (!token) return <ErrorState title="Resultater" message="Mangler innloggingstoken" />;
  const [res, def] = await Promise.all([getSurveyResults(token, id), getSurveyPreview(id)]);
  if (res.status === "not-found") notFound();
  if (res.status === "error") return <ErrorState title="Resultater" message="Kunne ikke hente resultatene." />;
  const s = res.data;
  const period = `${formatDate(s.starts)}–${formatDate(s.ends)}`;
  const responses = s.suppressed ? UNDER_FIVE : formatNumber(s.responses);

  return (
    <InsightPage
      title={s.title}
      description="Resultater fra brukerundersøkelsen."
      actions={<PrintButton>Lagre som PDF</PrintButton>}
      className="print-report survey-print"
      printHeader={<PrintHeader title={s.title} lines={[`${period} · ${responses} svar`]} />}
      feedback={false}
      collapseSource
      source={
        !s.suppressed &&
        !!s.questions?.length && (
          <BodyShort>
            Spørsmål som ble endret underveis, vises med én tabell per versjon. Fritekstsvarene har egen side og er ikke
            med i PDF-en.
          </BodyShort>
        )
      }
    >
      <DocumentTitle title={`${s.title} – resultater`} />
      <div className="print-hidden">
        <InsightSection id="kort-fortalt" title="Kort fortalt">
          <BodyShort size="small" textColor="subtle">
            Periode: {period} ·{" "}
            <Tag size="small" variant="neutral">
              {s.status}
            </Tag>
          </BodyShort>
          <StatStrip>
            <StatCard title="Svar">
              <Heading as="p" size="xlarge">
                {responses}
              </Heading>
            </StatCard>
          </StatStrip>
          <HStack gap="space-16">
            <Link href="/admin/undersokelser">Alle undersøkelser</Link>
            <Link href="/admin/undersokelser/sammenlign">Sammenlign runder</Link>
            <Link href={`/admin/undersokelser/${id}/fritekst`}>Se fritekstsvarene</Link>
            <Button as="a" href={`/api/admin/surveys/${id}/export`} size="small" variant="secondary">
              Last ned svar (CSV)
            </Button>
          </HStack>
        </InsightSection>
      </div>
      {s.suppressed ? (
        <Alert variant="info">For få svar til å vise resultater ({UNDER_FIVE}).</Alert>
      ) : !s.questions?.length ? (
        <Alert variant="info">Ingen spørsmål er tilgjengelige for denne undersøkelsen.</Alert>
      ) : (
        <SurveyQuestions questions={s.questions} def={def} />
      )}
    </InsightPage>
  );
}
