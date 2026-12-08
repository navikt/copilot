import { notFound } from "next/navigation";
import { isName } from "@/lib/fleet-names";
import { fleetApi, fleetLoad, requireFleet } from "@/lib/fleet-control";
import { FleetFrame, teamNavLoader } from "../frame";
import { FleetProblemAlert } from "../fleet-ui";
import { BindingForm } from "../app-tilgang";

/** The create and edit pages: the team's profiles and Nais apps, and for edit the binding as loaded. */
export async function BindingFormPage({
  namespace,
  name,
  profile,
}: {
  namespace: string;
  name?: string;
  profile?: string;
}) {
  requireFleet();
  if (!isName(namespace) || (name !== undefined && !isName(name))) notFound();
  const navFor = teamNavLoader(namespace);
  const result = await fleetLoad(async () => {
    const [me, agents, apps, binding] = await Promise.all([
      fleetApi.whoami(),
      fleetApi.agents(namespace),
      fleetApi.apps(namespace).then(
        (a) => a.items,
        () => null
      ),
      name ? fleetApi.binding(namespace, name) : undefined,
    ]);
    return { teams: me.teams, profiles: agents.items.map((a) => a.metadata.name), apps, binding };
  });
  return (
    <FleetFrame
      nav={"data" in result ? await navFor(result.data.teams) : undefined}
      title={name ? `Endre ${name}` : "Ny App-tilgang"}
      description={`Hvilke apper i ${namespace} som kan bestille agentjobber med en agentprofil.`}
      crumbs={[
        { label: namespace, href: `/fleet?team=${namespace}#app-tilgang` },
        ...(name ? [{ label: name, href: `/fleet/app-tilgang/${namespace}/${name}` }] : []),
      ]}
    >
      {"problem" in result ? (
        <FleetProblemAlert problem={result.problem} />
      ) : (
        <BindingForm
          team={namespace}
          profiles={result.data.profiles}
          apps={result.data.apps}
          binding={result.data.binding}
          profile={profile && isName(profile) ? profile : undefined}
        />
      )}
    </FleetFrame>
  );
}
