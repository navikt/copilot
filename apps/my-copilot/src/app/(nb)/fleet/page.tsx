import type { Metadata } from "next";
import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import { Alert, BodyLong, Heading, HStack, VStack } from "@navikt/ds-react";
import { fleetApi, fleetLoad, requireFleet } from "@/lib/fleet-control";
import { fullName, getUser } from "@/lib/auth";
import { TEAM_COOKIE } from "@/lib/fleet-names";
import { FleetFrame, fleetRobots } from "./frame";
import { LinkText } from "./nav";
import { FleetProblemAlert, KortFortalt, RegisterButton, TeamSections, TeamStats } from "./fleet-ui";
import { ServerInbox } from "./inbox";
import { environmentsForCaller, loadDevServers } from "@/lib/fleet-v1/page";
import { localEnvironment } from "@/lib/fleet-v1/env";
import { TeamChooser, UnknownTeam } from "./catalog";
import { approvalRule, PLATFORM_TEAM } from "@/lib/fleet-approval";
import { BindingList } from "./app-tilgang";

const DNS_LABEL = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

export const metadata: Metadata = {
  title: "Fleet",
  description: "MCP-serverne og agentprofilene til teamet ditt.",
  robots: fleetRobots,
};

type Props = { searchParams: Promise<{ team?: string }> };

export default async function FleetPage({ searchParams }: Props) {
  requireFleet();
  const { team } = await searchParams;
  // ?team= (empty) asks for the chooser; no ?team falls back to the remembered team.
  const last = (await cookies()).get(TEAM_COOKIE)?.value;
  const asked = team ?? last;
  const wanted = asked && DNS_LABEL.test(asked) ? asked : undefined;
  const result = await fleetLoad(async () => {
    const me = await fleetApi.whoami();
    const [teams, pending] = await Promise.all([
      Promise.all(
        me.teams.map(async (team) => {
          const [s, a] = await Promise.all([fleetApi.servers(team), fleetApi.agents(team)]);
          return { team, servers: s.items, agents: a.items };
        })
      ),
      fleetApi.pending(),
    ]);
    return { teams, pending: pending.items, me: me.name, approver: me.teams.includes(PLATFORM_TEAM) };
  });
  if ("problem" in result) {
    return (
      <FleetFrame title="Fleet" description="MCP-serverne og agentprofilene til teamet ditt.">
        <FleetProblemAlert problem={result.problem} />
      </FleetFrame>
    );
  }
  const { teams, pending, me, approver } = result.data;
  const myName = fullName(await getUser(false));
  // No team: the catalogue explains how to start.
  if (teams.length === 0) redirect("/fleet/katalog");
  const remembered = team === undefined ? teams.find((t) => t.team === wanted) : undefined;
  const picked = team
    ? teams.find((t) => t.team === wanted)
    : (remembered ?? (team === undefined && teams.length === 1 ? teams[0] : undefined));
  const unknown = team && !picked ? team : undefined;
  // Only a caller who sees both planes gets environments on the lists; everyone else gets the page as before.
  const devServers =
    picked && (await environmentsForCaller()).includes("dev-gcp") && localEnvironment() === "prod-gcp"
      ? await loadDevServers(picked.team)
      : undefined;
  // App-tilgang is a section of its own: a failed read leaves the rest of the page.
  const bindings = picked
    ? await fleetApi.bindings(picked.team).then(
        (l) => l.items,
        () => null
      )
    : null;

  return (
    <FleetFrame
      title={picked ? picked.team : "Velg team"}
      description={
        picked
          ? "MCP-serverne til teamet, og det som venter på dere."
          : "Du er med i flere team. Fleet viser alltid ett team om gangen. Vi husker valget ditt til neste gang."
      }
      crumbs={picked ? [] : false}
      bare={!picked}
      action={picked ? <RegisterButton team={picked.team} /> : undefined}
      nav={
        picked
          ? {
              team: picked.team,
              teams: teams.map((t) => t.team),
              // Same count as the «Venter på godkjenning» card.
              pending: picked.servers.filter((s) => s.status.pending).length,
              approver,
            }
          : undefined
      }
    >
      {picked ? (
        <>
          <TeamStats servers={picked.servers} me={me} />
          {/* Outside the pending block: in dev nothing waits, yet the dev-only notice still applies. */}
          <BodyLong size="small">{approvalRule()}</BodyLong>
          {(pending.length > 0 || picked.servers.some((s) => s.status.pending)) && (
            <VStack gap="space-12">
              <HStack justify="space-between" align="end" gap="space-8">
                <Heading id="til-godkjenning" level="2" size="medium">
                  Til godkjenning
                </Heading>
              </HStack>
              <ServerInbox servers={picked.servers} me={me} myName={myName} approver={approver} />
              {pending.length > 0 && (
                <BodyLong>
                  {pending.length === 1 ? "1 agentprofil venter" : `${pending.length} agentprofiler venter`} på at dere
                  godkjenner tilgang.{" "}
                  <LinkText href={`/fleet/agenter?team=${picked.team}#venter-pa-tilgang`}>Se agentprofilene</LinkText>
                </BodyLong>
              )}
            </VStack>
          )}
          <TeamSections teams={[picked]} approver={approver} devServers={devServers} />
          {bindings ? (
            <BindingList bindings={bindings} team={picked.team} />
          ) : (
            <Alert variant="warning" size="small">
              Vi fikk ikke hentet App-tilgang for {picked.team}. Last inn siden på nytt om litt.
            </Alert>
          )}
          <KortFortalt collapsed>
            <BodyLong>
              Teamet registrerer en <strong>MCP-server</strong>. Team copilot godkjenner. Kjører den gjennom Fleet, får
              den en <strong>URL</strong> i fleet-gateway, <code>/mcp/team/navn</code>, og team dere godkjenner tilgang
              for, kan bruke den. Bare-registeret-oppføringer får ingen URL.
            </BodyLong>
            <BodyLong>
              En <strong>agentprofil</strong> bestemmer hvilken app som får bruke hvilke verktøy på hvilke MCP-servere,
              på vegne av en innlogget bruker. Teamet bak MCP-serveren godkjenner tilgangen.
            </BodyLong>
            <BodyLong>
              <strong>App-tilgang</strong> sier hvilke Nais-apper som kan bestille agentjobber med en agentprofil. En
              annen på teamet godkjenner. Er appen ny i Fleet, godkjenner team copilot også.
            </BodyLong>
          </KortFortalt>
        </>
      ) : (
        <>
          {unknown && <UnknownTeam team={unknown} />}
          <TeamChooser
            last={last}
            teams={teams.map((t) => ({
              team: t.team,
              servers: t.servers.length,
              pending: t.servers.filter((s) => s.status.pending).length,
            }))}
          />
        </>
      )}
    </FleetFrame>
  );
}
