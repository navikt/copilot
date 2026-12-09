import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { isName } from "@/lib/fleet-names";
import { FleetControlError, fleetApi, fleetLoad, requireFleet } from "@/lib/fleet-control";
import { FleetFrame, fleetRobots, teamNavLoader } from "../../../frame";
import { FleetProblemAlert, StatusTag } from "../../../fleet-ui";
import { BindingDetail } from "../../../app-tilgang";
import { bindingCrumb, bindingState } from "../../../app-tilgang-state";

export const metadata: Metadata = { title: "App-tilgang", robots: fleetRobots };

type Props = { params: Promise<{ namespace: string; name: string }> };

const hidden = (err: unknown) => err instanceof FleetControlError && (err.status === 403 || err.status === 404);

export default async function BindingPage({ params }: Props) {
  requireFleet();
  const { namespace, name } = await params;
  if (!isName(namespace) || !isName(name)) notFound();
  const navFor = teamNavLoader(namespace);
  const result = await fleetLoad(async () => {
    const me = await fleetApi.whoami();
    const member = me.teams.includes(namespace);
    let teamErr: unknown;
    const team = member ? await fleetApi.binding(namespace, name).catch((err) => ((teamErr = err), null)) : null;
    if (teamErr && !hidden(teamErr)) throw teamErr;
    // Team copilot is in no team, or may also be in this one: its view exists only while the binding waits for it.
    const waitsForOperator = !team || team.status.conditions?.some((c) => c.reason === "AwaitingOperatorApproval");
    const operator = waitsForOperator
      ? await fleetApi.operatorBinding(namespace, name).catch((err) => {
          if (hidden(err)) return null;
          throw err;
        })
      : null;
    const b = team ?? operator;
    if (!b) throw teamErr ?? new FleetControlError(404);
    const events = team ? (await fleetApi.bindingHistory(namespace, name)).items : null;
    return { b, events, me: me.name, teams: me.teams, member: !!team, operatorView: !!operator };
  });
  return (
    <FleetFrame
      nav={"data" in result ? await navFor(result.data.teams) : undefined}
      title={name}
      description={`App-tilgang i ${namespace}`}
      crumbs={[bindingCrumb(namespace, "data" in result && !result.data.member && result.data.operatorView)]}
      titleTag={"data" in result ? <StatusTag s={bindingState(result.data.b)} /> : undefined}
    >
      {"problem" in result ? (
        <FleetProblemAlert problem={result.problem} />
      ) : (
        <BindingDetail
          b={result.data.b}
          events={result.data.events}
          me={result.data.me}
          member={result.data.member}
          operatorView={result.data.operatorView}
        />
      )}
    </FleetFrame>
  );
}
