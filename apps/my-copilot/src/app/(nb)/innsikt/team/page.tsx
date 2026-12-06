import { Suspense, cache } from "react";
import type { Metadata } from "next";
import { BodyShort } from "@navikt/ds-react";
import { InsightPage, InsightSection } from "@/components/insight-page";
import TeamGrossUsage from "@/components/team-gross-usage";
import ErrorState, { SectionError } from "@/components/error-state";
import { getMyTeams, getTeamGrossOverview, getTeamNetOverview } from "@/lib/cached-bigquery";
import { getUser, getUserToken } from "@/lib/auth";
import { BackendApiError } from "@/lib/backend-api";
import { teamInsightMonth } from "@/lib/month-utils";
import TeamControls from "@/components/team-controls";
import type { SearchParams } from "@/components/admin/period-picker";
import TeamSpendSkeleton from "./team-spend-skeleton";

// Shared by the section and «Sist oppdatert» so the no-store request runs once per render.
const grossOverview = cache(getTeamGrossOverview);
const myTeamsOf = cache(getMyTeams);

export const metadata: Metadata = {
  title: "Team",
  description: "Copilot-bruk og kostnad per team i Nav.",
};

async function TeamSpend({ month, token, params }: { month: string; token: string; params: SearchParams }) {
  let gross;
  try {
    gross = await grossOverview(month, token);
  } catch (error) {
    console.error("[team] Gross usage failed:", error);
    return (
      <TeamControls month={month} searchParams={params}>
        <SectionError message="Kunne ikke hente teamenes brutto KI-bruk." />
      </TeamControls>
    );
  }
  if (!gross.last_usage_day)
    return (
      <TeamControls month={month} searchParams={params}>
        <BodyShort>Ingen teamdata for denne måneden.</BodyShort>
      </TeamControls>
    );

  let net = null;
  try {
    net = await getTeamNetOverview(month, token);
  } catch (error) {
    console.error("[team] Net usage failed:", error);
  }
  let myTeams: string[] | null = null;
  try {
    myTeams = await myTeamsOf(token);
  } catch (error) {
    // 403: no linked GitHub account, an expected state the page degrades for.
    (error instanceof BackendApiError && error.status === 403 ? console.warn : console.error)(
      "[team] Caller teams unavailable:",
      error
    );
  }
  const comparisonReason = {
    ok: "Endring viser forskjellen fra forrige måned. En strek betyr at teamet ikke kan sammenlignes.",
    current_month: "Endring vises når måneden er ferdig.",
    previous_net_missing: "Endring mangler fordi fakturert forbruk for forrige måned ikke er tilgjengelig.",
    incomplete: "Endring mangler fordi en av månedene har ufullstendige data.",
  }[(net ?? gross).comparison];
  const mine = new Set(myTeams?.map((team) => team.toLowerCase()));
  const hasMine =
    myTeams === null ? undefined : (net ?? gross).teams.some((team) => mine.has(team.team_slug.toLowerCase()));
  return (
    <TeamControls month={month} searchParams={params} hasMine={hasMine}>
      <TeamGrossUsage data={gross} net={net} myTeams={myTeams} comparisonReason={comparisonReason} />
    </TeamControls>
  );
}

export default async function TeamPage({ searchParams }: { searchParams: Promise<SearchParams> }) {
  await getUser();
  const token = await getUserToken();
  const params = await searchParams;
  const month = teamInsightMonth(typeof params.month === "string" ? params.month : undefined);

  if (!token) return <ErrorState message="Mangler innloggingstoken" />;

  return (
    <InsightPage
      title="Team"
      description="Copilot-bruk og kostnad per team i Nav."
      intro="Se hva hvert team bruker på Copilot i en måned, og hvordan det endrer seg fra forrige måned. Velg måned for å se tidligere tall."
      updated={async () => (await grossOverview(month, token)).last_usage_day}
      source={
        <>
          Brutto bruk kommer fra <code>/usage/team-gross</code>, og fakturert forbruk fra <code>/usage/team-net</code>.
          Begge viser én kalendermåned, tidligst mai 2026. Brutto bruk oppdateres daglig, og «Sist oppdatert» er siste
          dag med brutto bruk i måneden du har valgt. Fakturert forbruk finnes først når måneden er avsluttet og
          fakturaen er lest inn, og fordelingen på dager er et anslag. En person som er med i flere team, telles i hvert
          av dem. CSV-filen under «Hittil i år» kommer fra <code>/usage/team-year</code> og regner hver måned på samme
          måte.
        </>
      }
    >
      <InsightSection id="teamkostnad" title="Kostnad og bruk">
        {/* Old links to the removed «Hittil i år» panel land here; the CSV is in the table. */}
        <div id="hittil-i-ar" />
        <Suspense
          fallback={
            <TeamControls month={month} searchParams={params}>
              <TeamSpendSkeleton />
            </TeamControls>
          }
        >
          <TeamSpend month={month} token={token} params={params} />
        </Suspense>
      </InsightSection>
    </InsightPage>
  );
}
