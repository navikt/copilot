import type { Metadata } from "next";
import { isName } from "@/lib/fleet-names";
import { notFound } from "next/navigation";
import { FleetControlError, fleetApi, fleetLoad, requireFleet } from "@/lib/fleet-control";
import { FleetFrame, fleetRobots, teamNavLoader } from "../../../frame";
import { AgentDetailView } from "../../../agent";
import { BindingList } from "../../../app-tilgang";
import { AgentStatusTag, FleetProblemAlert } from "../../../fleet-ui";

export const metadata: Metadata = { title: "Agentprofil", robots: fleetRobots };

type Props = { params: Promise<{ namespace: string; name: string }> };

export default async function AgentPage({ params }: Props) {
  requireFleet();
  const { namespace, name } = await params;
  if (!isName(namespace) || !isName(name)) notFound();
  const navFor = teamNavLoader(namespace);
  const result = await fleetLoad(async () => {
    const [read, me] = await Promise.all([
      fleetApi.agent(namespace, name).then(
        (p) => ({ p }),
        (err) => ({ err })
      ),
      fleetApi.whoami(),
    ]);
    if ("err" in read) throw read.err;
    const profile = read.p;
    // The history is for the owner team and the platform team: an MCP server's owner team sees the profile without it.
    const events = await fleetApi.history("agentprofiles", namespace, name).then(
      (h) => h.items,
      (err) => {
        if (err instanceof FleetControlError && err.status === 404) return null;
        throw err;
      }
    );
    // App-tilgang for this profile, for its own team only.
    const bindings = me.teams.includes(namespace)
      ? await fleetApi.bindings(namespace).then(
          (l) => l.items,
          () => null
        )
      : null;
    return { profile, events, teams: me.teams, me: me.name, bindings };
  });

  return (
    <FleetFrame
      nav={"data" in result ? await navFor(result.data.teams) : undefined}
      title={name}
      description={`Agentprofil i ${namespace}`}
      crumbs={[
        { label: namespace, href: `/fleet?team=${namespace}` },
        { label: "Agentprofiler", href: `/fleet/agenter?team=${namespace}` },
      ]}
      titleTag={"data" in result ? <AgentStatusTag profile={result.data.profile} /> : undefined}
    >
      {"problem" in result ? (
        <FleetProblemAlert problem={result.problem} />
      ) : (
        <AgentDetailView
          profile={result.data.profile}
          events={result.data.events}
          me={result.data.me}
          teams={result.data.teams}
        />
      )}
      {"data" in result && result.data.bindings && (
        <BindingList bindings={result.data.bindings} team={namespace} profile={name} />
      )}
    </FleetFrame>
  );
}
