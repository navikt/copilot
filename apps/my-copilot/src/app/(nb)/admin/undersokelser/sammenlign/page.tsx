import type { Metadata } from "next";
import { notFound, redirect } from "next/navigation";
import { Suspense } from "react";
import { Alert, BodyShort, Link } from "@navikt/ds-react";
import { PeriodPicker, searchParamEntries, type SearchParams } from "@/components/admin/period-picker";
import { InsightPage } from "@/components/insight-page";
import { SectionSkeleton } from "@/components/section-skeleton";
import ErrorState from "@/components/error-state";
import { getUserToken, requireAdmin } from "@/lib/auth";
import { getAdminSurveys, getSurveyComparison } from "@/lib/survey";
import { ComparisonMethod, ComparisonPrintHeader, ComparisonView } from "../comparison";

const path = "/admin/undersokelser/sammenlign";
const surveyId = /^[a-z0-9-]{1,64}$/;

export const metadata: Metadata = {
  title: "Sammenlign undersøkelser",
  description: "Svar fra to eller flere runder av brukerundersøkelsen, side om side.",
  robots: { index: false, follow: false },
};

async function Comparison({ token, ids }: { token: string; ids: string[] }) {
  const res = await getSurveyComparison(token, ids);
  if (res.status === "not-found") notFound();
  if (res.status === "error") return <Alert variant="error">Kunne ikke hente sammenligningen.</Alert>;
  return (
    <>
      <ComparisonPrintHeader waves={res.data.surveys} />
      <ComparisonView
        data={res.data}
        csvHref={`/api/admin/surveys/compare/export?ids=${ids.join(",")}`}
        waveHref={(id) => `/admin/undersokelser/${id}`}
      />
    </>
  );
}

export default async function ComparePage({ searchParams }: { searchParams: Promise<SearchParams> }) {
  await requireAdmin();
  const token = await getUserToken();
  if (!token) return <ErrorState title="Sammenlign" message="Mangler innloggingstoken" />;
  const params = await searchParams;
  const requested = params.ids;
  // A native GET form submits one ids parameter per select; shared links use a comma-separated value.
  if (Array.isArray(requested) && requested.length === 2 && requested.every((id) => surveyId.test(id))) {
    const query = new URLSearchParams(searchParamEntries(params));
    query.set("ids", requested.join(","));
    redirect(`${path}?${query}`);
  }

  const list = await getAdminSurveys(token);
  if (list.status === "not-found") notFound();
  if (list.status === "error") return <ErrorState title="Sammenlign" message="Kunne ikke hente undersøkelsene." />;
  const surveys = list.data.surveys;
  let ids = typeof requested === "string" ? requested.split(",") : [];
  const cleared = ids.length === 2 && ids[1] === "";
  if (cleared) ids = ids.slice(0, 1).filter(Boolean);
  if (
    (!cleared && ids.length < 2) ||
    ids.length > 4 ||
    new Set(ids).size !== ids.length ||
    !ids.every((id) => surveyId.test(id) && surveys.some((survey) => survey.id === id))
  ) {
    // Default: the two latest waves that have started in the newest wave's series, oldest first.
    const started = surveys.filter((s) => s.status !== "kommende").sort((a, b) => a.starts.localeCompare(b.starts));
    const series = started.at(-1)?.series;
    // No series: nothing says which surveys belong together, so pick none.
    ids = started
      .filter((s) => series && s.series === series)
      .slice(-2)
      .map((s) => s.id);
  }

  return (
    <InsightPage
      title="Sammenlign undersøkelser"
      description="Svar fra flere runder av brukerundersøkelsen, side om side."
      className="print-report survey-print"
      printHeader={null}
      feedback={false}
      collapseSource
      source={
        ids.length >= 2 && (
          <BodyShort>
            <ComparisonMethod groups="I påstandene teller bare svar fra dem som bruker KI-verktøy, i alle runder." />
          </BodyShort>
        )
      }
    >
      <Link href="/admin/undersokelser" className="print-hidden">
        Alle undersøkelser
      </Link>
      {surveys.length >= 2 && (
        <PeriodPicker
          action={path}
          name="ids"
          label="Første runde"
          value={ids[0] ?? ""}
          second={{ label: "Andre runde", value: ids[1] ?? "" }}
          appliedValues={ids}
          options={[{ value: "", label: "Velg runde" }, ...surveys.map((s) => ({ value: s.id, label: s.title }))]}
          searchParams={params}
          submitLabel="Sammenlign"
        />
      )}
      {ids.length < 2 ? (
        <Alert variant="info">Det trengs minst to runder for å sammenligne.</Alert>
      ) : (
        <Suspense fallback={<SectionSkeleton rows={6} />}>
          <Comparison token={token} ids={ids} />
        </Suspense>
      )}
    </InsightPage>
  );
}
