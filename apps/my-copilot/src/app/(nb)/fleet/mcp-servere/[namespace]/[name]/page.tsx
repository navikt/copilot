import type { Metadata } from "next";
import { isName } from "@/lib/fleet-names";
import { fullName, getUser } from "@/lib/auth";
import { notFound } from "next/navigation";
import { FleetControlError, fleetApi, fleetLoad, requireFleet, type Generation } from "@/lib/fleet-control";
import { Heading, Tag, VStack } from "@navikt/ds-react";
import { FleetFrame, fleetRobots, teamNavLoader } from "../../../frame";
import { LinkButton } from "../../../nav";
import { FleetProblemAlert, ServerStatusTag } from "../../../fleet-ui";
import { ServerDetail, ServerHeader } from "../../../server-detail";
import { ServerEnvironments } from "../../../environments";
import { ENV_LABEL } from "../../../fleet-status";
import { localEnvironment } from "@/lib/fleet-v1/env";
import { environmentsForCaller } from "@/lib/fleet-v1/page";
import { EntryHeader, ServerReadOnly } from "../../../catalog";
import { fleetGrafanaUrl } from "@/lib/fleet-grafana";
import { PLATFORM_TEAM } from "@/lib/fleet-approval";

export const metadata: Metadata = { title: "MCP-server", robots: fleetRobots };

// The caught 404; a Symbol cannot arrive as a response body.
const MISSING = Symbol("missing");

type Props = {
  params: Promise<{ namespace: string; name: string }>;
  searchParams?: Promise<{ sendt?: string; miljo?: string }>;
};

function hasExpired(expiresAt?: string) {
  return Date.parse(expiresAt ?? "") < Date.now();
}

export default async function ServerPage({ params, searchParams }: Props) {
  requireFleet();
  const { namespace, name } = await params;
  const query = await searchParams;
  if (!isName(namespace) || !isName(name)) notFound();
  const environments = await environmentsForCaller();
  // After a v1 edit the receipt belongs to the environment written to, not to this one.
  const sent = query?.sendt === "1";
  const receiptFor = sent ? environments.find((e) => e === query?.miljo) : undefined;
  const submitted = sent && query?.miljo === undefined;
  // With another environment on the page, a server missing here may still be there.
  const several = environments.length > 1;
  const navFor = teamNavLoader(namespace);
  // The server and its history are for the owner team and the platform team. Anyone else
  // gets 404 and sees the catalogue entry; an unpublished server stays «Fant ikke siden».
  const loaded = await fleetLoad(async () => {
    // Only a 404 on the server itself means another team's server; whoami and history must not decide.
    const server = await fleetApi.server(namespace, name).catch((err: unknown) => {
      if (err instanceof FleetControlError && err.status === 404) return null;
      throw err;
    });
    if (!server) {
      const [entry, me] = await Promise.all([
        fleetApi.catalogEntry(namespace, name).catch((err: unknown) => {
          // Only the server and its catalogue entry both missing here can mean «only in the other environment».
          if (several && err instanceof FleetControlError && err.status === 404) return MISSING;
          throw err;
        }),
        fleetApi.whoami(),
      ]);
      if (entry === MISSING) return { missing: true as const };
      // A successful answer with no entry is malformed, not «only in the other environment».
      if (!entry || typeof entry !== "object" || Array.isArray(entry)) throw new FleetControlError(503);
      return { owner: false as const, entry, myTeams: me.teams };
    }
    const [history, me, pending, entry] = await Promise.all([
      fleetApi.history("mcpservers", namespace, name),
      fleetApi.whoami(),
      // The agent profiles waiting for «gi tilgang»; a failure shows a warning, not an empty list.
      fleetApi.pending().catch(() => null),
      // Under «Åpen» the owner team sees its consumers (F183); the catalogue entry lists them.
      server.spec?.consumerAccess === "Open" ? fleetApi.catalogEntry(namespace, name).catch(() => null) : null,
    ]);
    const { publishedGeneration, pending: pendingVersion } = server.status;
    const lastGeneration = history.items.reduce(
      (last, event) => Math.max(last, event.generation ?? 0),
      Math.max(server.metadata.generation ?? 0, publishedGeneration ?? 0, pendingVersion?.generation ?? 0)
    );
    const requested = new Set(Array.from({ length: Math.min(lastGeneration, 50) }, (_, i) => lastGeneration - i));
    if (publishedGeneration) requested.add(publishedGeneration);
    if (pendingVersion) requested.add(pendingVersion.generation);
    const generations: Record<number, Generation> = Object.fromEntries(
      await Promise.all(
        Array.from(requested, async (generation) => {
          const snapshot = await fleetApi.serverGeneration(namespace, name, generation).catch(() => null);
          if (!snapshot) return [generation, null] as const;
          const by = snapshot.status.submittedBy;
          const imported = by?.kind === "System" && by.name === "seed";
          return [
            generation,
            {
              spec: snapshot.spec,
              submitted: !!by && !imported,
              approved: !!snapshot.status.approvedAt,
              imported,
            },
          ] as const;
        })
      )
    );
    return {
      owner: true as const,
      server,
      events: history.items,
      generations,
      versionsTruncated: requested.size < lastGeneration,
      pendingExpired: hasExpired(pendingVersion?.expiresAt),
      me: me.name,
      teams: me.teams,
      // The platform team also sees the server; only the owner team gets the edit form.
      inTeam: me.teams.includes(namespace),
      approver: me.teams.includes(PLATFORM_TEAM),
      agents: pending?.items ?? [],
      agentsFailed: pending === null,
      consumers: entry?.status.consumers ?? (entry ? [] : null),
    };
  });

  if ("data" in loaded && "missing" in loaded.data) {
    return (
      <FleetFrame
        title={name}
        crumbs={[{ label: namespace, href: `/fleet?team=${namespace}` }]}
        description={`MCP-serveren til ${namespace}`}
        nav={await navFor([])}
      >
        <ServerEnvironments team={namespace} name={name} environments={environments} submitted={receiptFor} />
      </FleetFrame>
    );
  }

  const result = loaded as
    | Exclude<typeof loaded, { data: unknown }>
    | { data: Exclude<Extract<typeof loaded, { data: unknown }>["data"], { missing: true }> };

  return (
    <FleetFrame
      title={name}
      crumbs={
        "data" in result && !result.data.owner
          ? [{ label: "Katalog", href: "/fleet/katalog" }]
          : [{ label: namespace, href: `/fleet?team=${namespace}` }]
      }
      titleTag={
        "data" in result ? (
          result.data.owner ? (
            <ServerStatusTag server={result.data.server} />
          ) : (
            <Tag size="small" variant="success">
              Publisert
            </Tag>
          )
        ) : undefined
      }
      action={
        "data" in result && !result.data.owner ? (
          result.data.entry.status.route && <LinkButton href="#be-om-tilgang">Be {namespace} om tilgang</LinkButton>
        ) : "data" in result && result.data.inTeam && !several ? (
          // With several environments the edit links sit in each environment's section.
          <LinkButton href={`/fleet/mcp-servere/${namespace}/${name}/endre`}>Endre</LinkButton>
        ) : undefined
      }
      description={
        "data" in result ? (
          result.data.owner ? (
            <ServerHeader server={result.data.server} />
          ) : (
            <EntryHeader entry={result.data.entry} />
          )
        ) : (
          `MCP-serveren til ${namespace}`
        )
      }
      nav={
        "data" in result
          ? await navFor(result.data.owner ? result.data.teams : result.data.myTeams, {
              inCatalog: !result.data.owner,
            })
          : undefined
      }
    >
      <VStack gap="space-24">
        <ServerEnvironments team={namespace} name={name} environments={environments} submitted={receiptFor} />
        {"problem" in result ? (
          <FleetProblemAlert problem={result.problem} />
        ) : !result.data.owner ? (
          <ServerReadOnly
            entry={result.data.entry}
            myTeams={result.data.myTeams}
            grafanaUrl={result.data.entry.status.route && fleetGrafanaUrl(result.data.entry.status.route.path)}
          />
        ) : (
          <VStack gap="space-16" as="section" aria-labelledby={several ? "lokalt-miljo" : undefined}>
            {several && (
              <Heading level="2" size="medium" id="lokalt-miljo">
                Godkjenning og historikk i {ENV_LABEL[localEnvironment() ?? ""]}
              </Heading>
            )}
            <ServerDetail
              submitted={submitted}
              environment={localEnvironment()}
              server={result.data.server}
              events={result.data.events}
              generations={result.data.generations}
              versionsTruncated={result.data.versionsTruncated}
              pendingExpired={result.data.pendingExpired}
              me={result.data.me}
              myName={fullName(await getUser(false))}
              owner={result.data.inTeam}
              approver={result.data.approver}
              agents={result.data.agents}
              agentsFailed={result.data.agentsFailed}
              consumers={result.data.consumers}
              grafanaUrl={
                result.data.server.status.publishedGeneration && result.data.server.status.route
                  ? fleetGrafanaUrl(result.data.server.status.route.path)
                  : undefined
              }
            />
          </VStack>
        )}
      </VStack>
    </FleetFrame>
  );
}
