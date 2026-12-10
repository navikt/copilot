import type { Metadata } from "next";
import { cookies } from "next/headers";
import { BodyLong, VStack } from "@navikt/ds-react";
import { getUserToken } from "@/lib/auth";
import { fleetApi, fleetLoad, requireFleet } from "@/lib/fleet-control";
import { TEAM_COOKIE, actorName, isName } from "@/lib/fleet-names";
import { repoById } from "@/lib/fleet/repo-tilgang";
import { FleetFrame, fleetRobots, teamNavLoader } from "../frame";
import { FleetProblemAlert, KortFortalt } from "../fleet-ui";
import { CreateRepoBinding, RepoBindingTable } from "./repo-tilgang";

export const metadata: Metadata = { title: "Repo-tilgang – Fleet", robots: fleetRobots };

type Props = { searchParams: Promise<{ team?: string }> };

/** The team's RepositoryBindings: which GitHub repos may apply Fleet resources for the team. */
export default async function RepoTilgangPage({ searchParams }: Props) {
  requireFleet();
  const asked = (await searchParams).team ?? (await cookies()).get(TEAM_COOKIE)?.value;
  const navFor = teamNavLoader(asked && isName(asked) ? asked : undefined);
  const result = await fleetLoad(async () => {
    const me = await fleetApi.whoami();
    const team = asked && isName(asked) && me.teams.includes(asked) ? asked : me.teams[0];
    const token = await getUserToken();
    const bindings = team ? (await fleetApi.repoBindings(team)).items : [];
    const rows = await Promise.all(
      bindings.map(async (binding) => {
        const [history, repo] = await Promise.all([
          fleetApi.repoBindingHistory(team!, binding.metadata.name).then((l) => l.items),
          token ? repoById(binding.spec.repositoryID, token) : null,
        ]);
        const created = history.find((e) => e.action === "repository_binding_created");
        return { binding, repo, history, createdBy: created?.actor ? actorName(created.actor) : "–" };
      })
    );
    return { team, teams: me.teams, rows };
  });
  if ("problem" in result)
    return (
      <FleetFrame title="Repo-tilgang" description="Repoene som kan endre teamets ressurser i Fleet.">
        <FleetProblemAlert problem={result.problem} />
      </FleetFrame>
    );
  const { team, teams, rows } = result.data;
  return (
    <FleetFrame
      title="Repo-tilgang"
      description="Repoene som kan endre teamets ressurser i Fleet."
      crumbs={team ? [{ label: team, href: `/fleet?team=${team}` }] : []}
      nav={team ? await navFor(teams, {}, team) : undefined}
    >
      {team ? (
        <VStack gap="space-32">
          <KortFortalt>
            <BodyLong>
              Et repo med tilgang kan sende endringer i Fleet-ressursene til {team} fra standard-branchen sin. Tilgangen
              gjelder med en gang. Alle i teamet ser hvem som ga og fjernet tilgang.
            </BodyLong>
          </KortFortalt>
          <RepoBindingTable team={team} rows={rows} />
          <CreateRepoBinding team={team} />
        </VStack>
      ) : (
        <BodyLong>Du må være med i et team i Nais for å gi repoer tilgang.</BodyLong>
      )}
    </FleetFrame>
  );
}
