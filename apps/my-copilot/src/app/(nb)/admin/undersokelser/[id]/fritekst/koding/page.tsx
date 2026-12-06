import type { Metadata } from "next";
import { Suspense } from "react";
import { notFound } from "next/navigation";
import { Alert, BodyShort, Link } from "@navikt/ds-react";
import { InsightPage, InsightSection } from "@/components/insight-page";
import { SectionError } from "@/components/error-state";
import { SectionSkeleton } from "@/components/section-skeleton";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { getSurveyCoding } from "@/lib/survey";
import { CodingPanel } from "./coding-panel";

export const metadata: Metadata = {
  title: "Koding av fritekst",
  description: "Koding av fritekstsvar etter kodeboka.",
  robots: { index: false, follow: false },
};

async function Coding({ id }: { id: string }) {
  const token = await getUserToken();
  if (!token) return <SectionError message="Mangler innloggingstoken" />;
  const res = await getSurveyCoding(token, id);
  if (res.status === "not-found") notFound();
  if (res.status === "error") return <SectionError message="Kunne ikke hente kodingen." />;
  return <CodingPanel coding={res.data} />;
}

export default async function SurveyCodingPage({ params }: { params: Promise<{ id: string }> }) {
  await requireAdmin();
  const { id } = await params;
  if (!/^[a-z0-9-]{1,64}$/.test(id)) notFound();

  return (
    <InsightPage
      title="Koding av fritekst"
      description="Én maskert tekst om gangen. Du ser modellens koder først når du har lagret dine egne."
      feedback={false}
      collapseSource
      source={
        <BodyShort>
          Kappa er samsvaret mellom deg og modellen per kategori. Under 0,6 slås kategorien sammen med partneren sin
          hvis paret når 0,6, ellers skjules den. Antall under 5 publiseres som «&lt;5».
        </BodyShort>
      }
    >
      <InsightSection id="kort-fortalt" title="Kort fortalt">
        <Alert variant="info" size="small">
          Kodingen din kan ikke endres etter at du har lagret den. Der du og modellen er uenige, avgjør du, og
          avgjørelsen logges med hvem og når, uten teksten.
        </Alert>
        <Link href={`/admin/undersokelser/${id}/fritekst`}>Tilbake til fritekstsvarene</Link>
      </InsightSection>
      <Suspense fallback={<SectionSkeleton chart={false} rows={4} />}>
        <Coding id={id} />
      </Suspense>
    </InsightPage>
  );
}
