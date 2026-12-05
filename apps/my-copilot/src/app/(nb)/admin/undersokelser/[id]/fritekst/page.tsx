import type { Metadata } from "next";
import { Suspense } from "react";
import { notFound } from "next/navigation";
import { Alert, BodyShort, HStack, Link } from "@navikt/ds-react";
import { InsightPage, InsightSection } from "@/components/insight-page";
import { SectionError } from "@/components/error-state";
import { SectionSkeleton } from "@/components/section-skeleton";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { getSurveyFreetext } from "@/lib/survey";
import { FreetextList } from "./freetext-list";

export const metadata: Metadata = {
  title: "Fritekstsvar",
  description: "Fritekstsvar fra en brukerundersøkelse.",
  robots: { index: false, follow: false },
};

async function Freetext({ id }: { id: string }) {
  const token = await getUserToken();
  if (!token) return <SectionError message="Mangler innloggingstoken" />;
  const res = await getSurveyFreetext(token, id);
  if (res.status === "not-found") notFound();
  if (res.status === "error") return <SectionError message="Kunne ikke hente fritekstsvarene." />;
  return <FreetextList surveyId={id} fields={res.data.fields} />;
}

export default async function SurveyFreetextPage({ params }: { params: Promise<{ id: string }> }) {
  await requireAdmin();
  const { id } = await params;
  if (!/^[a-z0-9-]{1,64}$/.test(id)) notFound();

  return (
    <InsightPage
      title="Fritekstsvar"
      description="Svarene vises hver for seg, i tilfeldig rekkefølge."
      feedback={false}
      collapseSource
      source={
        <BodyShort>Skjulte svar vises ikke her eller i eksporten, men ligger i databasen til de slettes.</BodyShort>
      }
    >
      <InsightSection id="kort-fortalt" title="Kort fortalt">
        <Alert variant="warning" size="small">
          E-postadresser, telefonnumre, fødselsnumre, IP-adresser, brukernavn og lenker er maskert. Navn er ikke
          maskert. Skjul svar som kan peke ut en person.
        </Alert>
        <HStack gap="space-24">
          <Link href={`/admin/undersokelser/${id}`}>Tilbake til resultatene</Link>
          <Link href={`/admin/undersokelser/${id}/fritekst/koding`}>Kod fritekstsvarene</Link>
        </HStack>
      </InsightSection>
      <Suspense fallback={<SectionSkeleton chart={false} rows={4} />}>
        <Freetext id={id} />
      </Suspense>
    </InsightPage>
  );
}
