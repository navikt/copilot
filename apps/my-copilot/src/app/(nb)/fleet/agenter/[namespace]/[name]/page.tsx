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
    const hidden = (err: unknown) => err instanceof FleetControlError && (err.status === 403 || err.status === 404);
    if ("err" in read && !hidden(read.err)) throw read.err;
    const team = "p" in read ? read.p : null;
    // Team copilot's view exists only while the profile waits for it; fleet-control decides who is in the group.
    const member = me.teams.includes(namespace);
    const waits = !member || !team || team.status.conditions?.some((c) => c.reason === "AwaitingOperatorApproval");
    const operator = waits
      ? await fleetApi.operatorProfile(namespace, name).catch((err) => {
          if (hidden(err)) return null;
          throw err;
        })
      : null;
    // A non-member's team view is an excerpt: team copilot's full view wins when it has one.
    const profile = (member ? team : null) ?? operator ?? team;
    if (!profile) throw "err" in read ? read.err : new FleetControlError(404);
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
    return { profile, events, teams: me.teams, me: me.name, bindings, operatorView: !!operator, member };
  });

  return (
    <FleetFrame
      nav={"data" in result ? await navFor(result.data.teams) : undefined}
      title={name}
      description={`Agentprofil i ${namespace}`}
      crumbs={
        // Team copilot outside the team cannot open the team's pages.
        "data" in result && !result.data.member && result.data.operatorView
          ? [{ label: "App-tilgang til godkjenning", href: "/fleet/app-tilgang" }]
          : [
              { label: namespace, href: `/fleet?team=${namespace}` },
              { label: "Agentprofiler", href: `/fleet/agenter?team=${namespace}` },
            ]
      }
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
          operatorView={result.data.operatorView}
        />
      )}
      {"data" in result && result.data.bindings && (
        <BindingList bindings={result.data.bindings} team={namespace} profile={name} />
      )}
    </FleetFrame>
  );
}
