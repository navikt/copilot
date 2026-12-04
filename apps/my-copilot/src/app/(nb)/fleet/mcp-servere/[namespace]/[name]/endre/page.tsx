import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { isLocalDev } from "@/lib/backend-api";
import { isName, hasCondition } from "@/lib/fleet-names";
import { FleetControlError, fleetApi, fleetLoad, requireFleet } from "@/lib/fleet-control";
import { ENV_LABEL } from "../../../../fleet-status";
import { FleetFrame, fleetRobots, teamNavLoader } from "../../../../frame";
import { FleetProblemAlert } from "../../../../fleet-ui";
import { EditServer } from "../../../../server-edit";
import { localEnvironment, visibleEnvironments } from "@/lib/fleet-v1/env";
import { loadEnvironmentServer } from "@/lib/fleet-v1/page";
import { CHANGE_RULE } from "@/lib/fleet-approval";
import { isRegistryOnly } from "@/lib/fleet-wizard";

export const metadata: Metadata = { title: "Endre MCP-server", robots: fleetRobots };

type Props = {
  params: Promise<{ namespace: string; name: string }>;
  searchParams?: Promise<{ miljo?: string }>;
};

export default async function EditServerPage({ params, searchParams }: Props) {
  requireFleet();
  const { namespace, name } = await params;
  const { miljo } = (await searchParams) ?? {};
  if (!isName(namespace) || !isName(name)) notFound();
  // ?miljo= edits in that environment through /api/fleet/v1; an environment this page may not call is 404.
  const environment = miljo === undefined ? undefined : visibleEnvironments().find((e) => e === miljo);
  if (miljo !== undefined && !environment) notFound();
  const navFor = teamNavLoader(namespace);
  // Outside fleetLoad: a signed-out person is sent to log in, not shown an outage.
  const found = environment ? await loadEnvironmentServer(environment, namespace, name) : undefined;
  const result = await fleetLoad(async () => {
    if (environment && found) {
      const me = await fleetApi.whoami().catch(() => ({ teams: [] as string[] }));
      if (found.state === "unavailable") throw new FleetControlError(503);
      // Only the owner team gets a precondition; the controller checks it again.
      if (found.state === "notFound" || !found.precondition) return null;
      const registryOnly = isRegistryOnly(found.server.status.pending?.spec ?? found.server.spec);
      const local = environment === localEnvironment();
      // The app picker is the local controller's; another environment enters the address by hand.
      const apps =
        registryOnly || !local
          ? null
          : await fleetApi.apps(namespace).then(
              (l) => l.items,
              () => null
            );
      return { server: found.server, precondition: found.precondition, teams: me.teams, apps, registryOnly };
    }
    const server = await fleetApi.server(namespace, name).catch((err: unknown) => {
      if (err instanceof FleetControlError && err.status === 404) return null;
      throw err;
    });
    const me = await fleetApi.whoami();
    // Only the owner team edits; fleet-control checks it again.
    if (!server || !me.teams.includes(namespace)) return null;
    const registryOnly = isRegistryOnly(server.status.pending?.spec ?? server.spec);
    const apps = registryOnly
      ? null
      : await fleetApi.apps(namespace).then(
          (l) => l.items,
          () => null
        );
    return { server, precondition: undefined, teams: me.teams, apps, registryOnly };
  });
  if ("data" in result && !result.data) notFound();
  // Same rule as fleet-control: outside dev-*, write tools need a ROS. Local dev counts as dev.
  const requireRos = environment
    ? environment === "prod-gcp"
    : !isLocalDev() && !(process.env.NAIS_CLUSTER_NAME ?? "").startsWith("dev-");
  const data = "data" in result ? result.data : null;
  // A revoked or never published server has nothing to compare with: everything waits for team copilot.
  const revoked = !!data && hasCondition(data.server, "Revoked");
  const live = data && data.server.status.publishedGeneration && !hasCondition(data.server, "Revoked");
  // Dev publishes at once, but a revoked server waits for team copilot there too (as in fleet-control).
  const rule = revoked
    ? "Serveren er avpublisert. Den nye versjonen må godkjennes av team copilot."
    : data?.registryOnly
      ? ""
      : environment === "dev-gcp"
        ? "I Dev publiseres den med en gang."
        : CHANGE_RULE;
  return (
    <FleetFrame
      title={`Endre ${name}${environment ? ` i ${ENV_LABEL[environment]}` : ""}`}
      crumbs={[
        { label: namespace, href: `/fleet?team=${namespace}` },
        { label: name, href: `/fleet/mcp-servere/${namespace}/${name}` },
      ]}
      description={`Endringen blir en ny versjon. ${rule}`.trim()}
      nav={data ? await navFor(data.teams) : undefined}
    >
      {"problem" in result ? (
        <FleetProblemAlert problem={result.problem} />
      ) : (
        data && (
          <EditServer
            server={data.server}
            published={live ? data.server.spec : undefined}
            apps={data.apps}
            requireRos={requireRos}
            // «Hent verktøy» runs against the local gateway, so another environment enters tools by hand.
            discoveryEnabled={!!process.env.FLEET_GATEWAY_URL && (!environment || environment === localEnvironment())}
            environment={environment}
            precondition={data.precondition}
          />
        )
      )}
    </FleetFrame>
  );
}
