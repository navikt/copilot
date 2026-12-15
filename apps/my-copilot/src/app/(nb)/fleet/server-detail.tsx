"use client";

import { type ReactNode } from "react";
import NextLink from "next/link";
import {
  Alert,
  BodyLong,
  BodyShort,
  Box,
  Button,
  Checkbox,
  CopyButton,
  Detail,
  ExpansionCard,
  HGrid,
  Hide,
  HStack,
  Link,
  Heading,
  Show,
  Stack,
  Table,
  Tag,
  Textarea,
  VStack,
} from "@navikt/ds-react";
import { ExternalLinkIcon } from "@navikt/aksel-icons";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { actorName, hasCondition } from "@/lib/fleet-names";
import type {
  AgentProfile,
  AuditEvent,
  Generation,
  MCPServer,
  MCPServerSpec,
  RegistryEntry,
} from "@/lib/fleet-control";
import {
  AUTH_LABEL,
  ACCESS_LABEL,
  accessLabel,
  accessRank,
  isRegistryOnly,
  levels,
  registryRunLabel,
  riskLabel,
} from "@/lib/fleet-wizard";
import { APPROVAL_RULE, APPROVER, CHANGE_RULE, ownVersionText, waitingText } from "@/lib/fleet-approval";
import {
  ACTIONS,
  ActionError,
  ConfirmForm,
  FleetTable,
  KortFortalt,
  SERVER_GROUPS,
  SubmittedAlert,
  linkClass,
  useFleetPost,
} from "./fleet-ui";
import { categoryLabel, date, serverShortNext } from "./fleet-status";
import { Initials, WaitingForAccess } from "./inbox";
import { AccessPolicy } from "./server-form";

export function ServerDetail({
  server,
  events,
  generations = {},
  versionsTruncated = false,
  pendingExpired = false,
  me,
  myName,
  owner = false,
  approver = false,
  agents = [],
  agentsFailed = false,
  consumers,
  grafanaUrl,
  submitted = false,
  environment,
}: {
  server: MCPServer;
  events: AuditEvent[];
  generations?: Record<number, Generation>;
  versionsTruncated?: boolean;
  pendingExpired?: boolean;
  submitted?: boolean;
  /** The environment this page runs in (dev-gcp or prod-gcp), for the receipt wording. */
  environment?: string;
  me?: string;
  /** The signed-in person's name from the login token, for the initials. */
  myName?: string;
  // In the owner team: only then the edit form shows. fleet-control checks it again.
  owner?: boolean;
  // In the platform team: only then «Godkjenn» shows. fleet-control checks it again.
  approver?: boolean;
  agents?: AgentProfile[];
  agentsFailed?: boolean;
  /** The live agent profiles with access (catalogue entry), for the owner team under «Åpen». null: not fetched. */
  consumers?: { namespace: string; name: string }[] | null;
  grafanaUrl?: string;
}) {
  const spec = server.status.pending?.spec ?? server.spec;
  const live = hasCondition(server, "Published") && !hasCondition(server, "Revoked");
  const { publishedGeneration, pending } = server.status;
  return (
    <VStack gap="space-24">
      {submitted && <SubmittedAlert server={server} environment={environment} />}
      {/* Only when something waits, as in the list (#3121); version numbers stay in the approval box. */}
      {serverShortNext(server) && !pendingExpired && (
        <KortFortalt>
          <BodyLong>Neste steg: {serverShortNext(server)}.</BodyLong>
        </KortFortalt>
      )}
      <ServerActions
        server={server}
        me={me}
        myName={myName}
        approver={approver}
        owner={owner}
        expired={pendingExpired}
      />
      {pending?.spec && (
        <VStack gap="space-8">
          <HStack justify="space-between" align="end" gap="space-8">
            <Heading level="2" size="medium" id="hva-endres">
              Hva endres
            </Heading>
            {publishedGeneration && (
              <BodyShort size="small">
                Publisert versjon {publishedGeneration} mot versjon {pending.generation}
              </BodyShort>
            )}
          </HStack>
          {!live && (
            <BodyShort size="small">
              {hasCondition(server, "Revoked") ? "Avpublisert" : "Ikke publisert ennå"}: alt under er nytt.
            </BodyShort>
          )}
          <Versjoner
            next={pending.spec}
            table={{
              before: live
                ? {
                    spec: server.spec,
                    heading: publishedGeneration ? `Publisert (versjon ${publishedGeneration})` : "Publisert",
                  }
                : undefined,
              after: `Venter (versjon ${pending.generation})`,
              label: "Versjonen som gjelder, og versjonen som venter",
            }}
          />
        </VStack>
      )}
      {live && (
        <VStack gap="space-8">
          <Heading level="2" size="medium">
            Bruk siste 7 dager
          </Heading>
          <Box background="default" borderWidth="1" borderColor="neutral-subtle" borderRadius="12" padding="space-20">
            <VStack gap="space-12">
              {/* shortcut: Fleet has no usage numbers per MCP server yet (#2753); Grafana has them. */}
              <HGrid columns={{ xs: 1, sm: 3 }} gap="space-16">
                {["Kall", "Unike brukere", "Konsumenter (team)"].map((l) => (
                  <VStack key={l} gap="space-4">
                    <BodyShort size="small">{l}</BodyShort>
                    <Heading level="3" size="large" as="p">
                      –
                    </Heading>
                  </VStack>
                ))}
              </HGrid>
              {grafanaUrl && (
                <BodyShort size="small">
                  Tallene kommer hit. Til da:{" "}
                  <Link href={grafanaUrl} target="_blank" rel="noopener noreferrer">
                    se kall og brukere i Grafana <ExternalLinkIcon fontSize="1rem" title="åpnes i ny fane" />
                  </Link>
                </BodyShort>
              )}
            </VStack>
          </Box>
        </VStack>
      )}
      {!isRegistryOnly(spec) && (
        <ConsumerAccess server={server} live={live} owner={owner} consumers={consumers} expired={pendingExpired} />
      )}
      {server.status.route && live ? (
        <VStack gap="space-16">
          <TestCurl path={server.status.route!.path} />
          {server.spec?.upstream && <AccessPolicy app={server.spec.upstream.app} />}
        </VStack>
      ) : null}
      <Versions
        server={server}
        events={events}
        generations={generations}
        versionsTruncated={versionsTruncated}
        pendingExpired={pendingExpired}
        owner={owner}
      />
      {agentsFailed ? (
        <Alert variant="warning" size="small">
          Vi fikk ikke hentet agentprofilene som venter på tilgang. Last inn siden på nytt.
        </Alert>
      ) : (
        <WaitingForAccess server={server} agents={agents} />
      )}
      <ServerDocs spec={spec} />
      {spec?.upstream && !(server.status.route && live) && <AccessPolicy app={spec.upstream.app} />}
      <Unpublish server={server} owner={owner} />
    </VStack>
  );
}

export function ServerHeader({ server }: { server: MCPServer }) {
  const spec = server.spec;
  const registryOnly = isRegistryOnly(spec);
  const tools = spec?.allowedTools?.length ?? 0;
  const path = server.status.route?.path;
  return (
    <VStack gap="space-8">
      {path && (
        <HStack gap="space-4" align="center" wrap={false}>
          <Detail as="code" className="min-w-0 [overflow-wrap:anywhere]">
            {path}
          </Detail>
          <CopyButton size="xsmall" copyText={path} title="Kopier URL-en" aria-label="Kopier URL-en" />
        </HStack>
      )}
      <HStack gap="space-16" wrap>
        <BodyShort size="small">{(registryOnly ? SERVER_GROUPS.registry : SERVER_GROUPS.fleet).label}</BodyShort>
        <BodyShort size="small">Team: {server.metadata.namespace}</BodyShort>
        <BodyShort size="small">{registryOnly ? registryRunLabel(spec?.registry) : `${tools} verktøy`}</BodyShort>
        {spec?.dataCategory && <BodyShort size="small">{categoryLabel(spec.dataCategory)}</BodyShort>}
      </HStack>
    </VStack>
  );
}

/** tools/list through fleet-gateway, for the owner team to try the published route. */
function TestCurl({ path }: { path: string }) {
  const curl = `curl -X POST https://<fleet-gateway>${path} \\
  -H "Authorization: Bearer $TOKEN" \\
  -H "Content-Type: application/json" \\
  -H "Accept: application/json, text/event-stream" \\
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'`;
  return (
    <VStack gap="space-8">
      <Heading level="2" size="medium">
        Test URL-en
      </Heading>
      <Box borderWidth="1" borderColor="neutral-subtle" borderRadius="8" className="overflow-hidden">
        <HStack
          justify="space-between"
          align="center"
          gap="space-8"
          paddingBlock="space-4"
          paddingInline="space-16"
          className="bg-[var(--ax-bg-neutral-soft)]"
        >
          <BodyShort size="small">Liste verktøyene (tools/list)</BodyShort>
          <CopyButton copyText={curl} text="Kopier" activeText="Kopiert" />
        </HStack>
        {/* The contrast text token on the strong background: the pair Aksel makes for WCAG AA. */}
        <Box
          padding="space-16"
          style={{ background: "var(--ax-bg-neutral-strong)", color: "var(--ax-text-neutral-contrast)" }}
        >
          <pre className="overflow-x-auto" role="region" tabIndex={0} aria-label="curl-kommando">
            <code>{curl}</code>
          </pre>
        </Box>
      </Box>
    </VStack>
  );
}

/**
 * spec.consumerAccess (F183): the level that applies, a looser one waiting for team copilot, and under «Åpen» the
 * consumers. Everyone who sees the page sees the level; only the owner team gets the link to change it.
 */
export function ConsumerAccess({
  server,
  live,
  owner,
  consumers,
  expired = false,
}: {
  server: MCPServer;
  live: boolean;
  owner: boolean;
  consumers?: { namespace: string; name: string }[] | null;
  expired?: boolean;
}) {
  const { namespace, name } = server.metadata;
  const now = live ? server.spec?.consumerAccess : undefined;
  const next = server.status.pending?.spec;
  // Not published: nothing applies yet, so show the level the waiting version asks for.
  const shown = live ? now : next?.consumerAccess;
  const looser = !!next && (!live || accessRank(next.consumerAccess) > accessRank(now));
  const waiting = looser && !expired;
  return (
    <VStack gap="space-8">
      <HStack justify="space-between" align="end" gap="space-8">
        <Heading level="2" size="medium">
          Tilgang for andre team
        </Heading>
        {owner && (
          <Link as={NextLink} href={`/fleet/mcp-servere/${namespace}/${name}/endre`}>
            Endre tilgangsnivå
          </Link>
        )}
      </HStack>
      <Box background="default" borderWidth="1" borderColor="neutral-subtle" borderRadius="12" padding="space-20">
        <VStack gap="space-12">
          <HStack gap="space-8" align="center">
            <BodyShort weight="semibold">{accessLabel(shown)}</BodyShort>
            {waiting && (
              <Tag size="small" variant="warning">
                Venter på {APPROVER}
              </Tag>
            )}
          </HStack>
          <BodyShort size="small">{ACCESS_LABEL[shown || "ApproveAll"]?.[1]}</BodyShort>
          {!live && waiting && (
            <BodyShort size="small">
              Versjonen er ikke publisert. Nivået gjelder når {APPROVER} har godkjent versjonen.
            </BodyShort>
          )}
          {live && waiting && (
            <BodyShort size="small">
              {namespace} vil endre nivået til «{accessLabel(next?.consumerAccess)}». Til {APPROVER} har godkjent
              endringen, gjelder «{accessLabel(now)}».
            </BodyShort>
          )}
          {looser && expired && (
            <BodyShort size="small">
              Fristen for å godkjenne «{accessLabel(next?.consumerAccess)}» er ute. {namespace} må sende inn versjonen
              på nytt.
            </BodyShort>
          )}
          {owner && now === "Open" && (
            <VStack gap="space-8">
              <Heading level="3" size="xsmall">
                Agentprofiler med tilgang
              </Heading>
              {consumers === null || consumers === undefined ? (
                <BodyShort size="small">Vi fikk ikke hentet listen. Last inn siden på nytt.</BodyShort>
              ) : consumers.length === 0 ? (
                <BodyShort size="small">Ingen agentprofiler har tilgang ennå.</BodyShort>
              ) : (
                <FleetTable aria-label="Agentprofiler med tilgang">
                  <Table.Header>
                    <Table.Row>
                      <Table.HeaderCell scope="col">Team</Table.HeaderCell>
                      <Table.HeaderCell scope="col">Agentprofil</Table.HeaderCell>
                    </Table.Row>
                  </Table.Header>
                  <Table.Body>
                    {consumers.map((c) => (
                      <Table.Row key={`${c.namespace}/${c.name}`}>
                        <Table.DataCell>{c.namespace}</Table.DataCell>
                        <Table.DataCell>{c.name}</Table.DataCell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </FleetTable>
              )}
            </VStack>
          )}
        </VStack>
      </Box>
    </VStack>
  );
}

const SHOWN_REGISTRY_FIELDS = [
  "name",
  "title",
  "description",
  "version",
  "websiteUrl",
  "repository",
  "tags",
  "remotes",
];
const otherRegistryFields = (r?: RegistryEntry) => {
  const rest = Object.entries(r ?? {}).filter(([k]) => !SHOWN_REGISTRY_FIELDS.includes(k));
  return rest.length ? JSON.stringify(Object.fromEntries(rest)) : "–";
};
// A header value would be public: show it so the approver can refuse it.
const headerText = (headers?: { name?: string; description?: string; value?: string }[]) =>
  headers?.length ? `(headere: ${JSON.stringify(headers)})` : "";

const specRows = (s?: MCPServerSpec): [string, string][] => [
  ["Datakategori", s?.dataCategory ? categoryLabel(s.dataCategory) : "–"],
  ["Tilgang for andre team", s ? accessLabel(s.consumerAccess) : "–"],
  ["Appen bak MCP-serveren", s?.upstream?.app ?? "–"],
  ["Intern URL til appen", s?.upstream?.url ?? "–"],
  ["Verktøy", s?.allowedTools?.join(", ") || "–"],
  ["Navn i registeret", s?.registry?.name ?? "–"],
  ["Tittel i registeret", s?.registry?.title || "–"],
  ["Kort beskrivelse i registeret", s?.registry?.description || "–"],
  ["Nettside", s?.registry?.websiteUrl || "–"],
  ["Repo", s?.registry?.repository?.url || "–"],
  [
    "Innlogging",
    s?.auth ? [AUTH_LABEL[s.auth.method]?.[0] ?? s.auth.method, s.auth.note].filter(Boolean).join(": ") : "–",
  ],
  ["Tagger", s?.registry?.tags?.join(", ") || "–"],
  ["Risikonivå", (s && [...levels(s)].map(([tool, risk]) => `${tool} (${riskLabel(risk)})`).join(", ")) || "–"],
  ["Registeroppføring", s?.registry ? s.registry.name || "Ja" : "–"],
  ["Lenke til ROS", s?.rosRef || "–"],
  ["Versjon i registeret", s?.registry?.version ?? "–"],
  [
    "URL-er i registeret",
    s?.registry?.remotes?.map((r) => [r.type, r.url, headerText(r.headers)].filter(Boolean).join(" ")).join(", ") ||
      "–",
  ],
  // Everything else in the entry publishes too, so the approver sees it.
  ["Andre felt i registeret", otherRegistryFields(s?.registry)],
];

const safeHref = (href?: string) => (href && /^(https?:|mailto:)/i.test(href) ? href : undefined);

// Readme headings sit under the h2 "Om MCP-serveren": h1 becomes h3, capped at h6.
const readmeHeadings = Object.fromEntries(
  [1, 2, 3, 4, 5, 6].map((n) => {
    const Tag = `h${Math.min(n + 2, 6)}` as "h3";
    return [`h${n}`, ({ children }: { children?: ReactNode }) => <Tag>{children}</Tag>];
  })
);

/** The readme is untrusted: raw HTML is skipped, links only for http/https/mailto, no images. */
export function ServerReadme({ markdown }: { markdown: string }) {
  return (
    <Markdown
      remarkPlugins={[remarkGfm]}
      skipHtml
      components={{
        a: ({ href, children }) => {
          const safe = safeHref(href);
          return safe ? (
            <a href={safe} className={linkClass} rel="noopener noreferrer">
              {children}
            </a>
          ) : (
            <span>{children}</span>
          );
        },
        img: ({ alt }) => <span>{alt}</span>,
        pre: ({ children }) => (
          <pre className="overflow-x-auto" role="region" tabIndex={0} aria-label="Kodeblokk">
            {children}
          </pre>
        ),
        ...readmeHeadings,
      }}
    >
      {markdown}
    </Markdown>
  );
}

function ServerDocs({ spec }: { spec?: MCPServerSpec }) {
  const tools = spec?.tools?.filter((t) => t.description) ?? [];
  if (!spec?.readme && !tools.length) return null;
  return (
    <ExpansionCard aria-label="Om MCP-serveren" size="small">
      <ExpansionCard.Header>
        <ExpansionCard.Title as="h2" size="small">
          Om MCP-serveren
        </ExpansionCard.Title>
      </ExpansionCard.Header>
      <ExpansionCard.Content>
        <VStack gap="space-8">
          {spec?.readme && (
            <div className="prose">
              <ServerReadme markdown={spec.readme} />
            </div>
          )}
          {tools.length > 0 && (
            <>
              <Show below="md">
                <VStack as="ul" gap="space-12" aria-label="Verktøy">
                  {tools.map((t) => (
                    <li key={t.name}>
                      <code className="[overflow-wrap:anywhere]">{t.name}</code>
                      {t.description && <BodyShort size="small">{t.description}</BodyShort>}
                    </li>
                  ))}
                </VStack>
              </Show>
              <Hide below="md">
                <FleetTable aria-label="Verktøy">
                  <Table.Body>
                    {tools.map((t) => (
                      <Table.Row key={t.name}>
                        <Table.HeaderCell scope="row">{t.name}</Table.HeaderCell>
                        <Table.DataCell>{t.description}</Table.DataCell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </FleetTable>
              </Hide>
            </>
          )}
        </VStack>
      </ExpansionCard.Content>
    </ExpansionCard>
  );
}

/** Tools in the pending version, with added ones marked «+» and removed ones struck through. */
function ToolDiff({ now, next }: { now?: string[]; next?: string[] }) {
  const before = new Set(now ?? []);
  const after = new Set(next ?? []);
  return (
    <HStack as="span" gap="space-4 space-8" wrap>
      {(next ?? []).map((t) =>
        before.has(t) ? (
          <span key={t}>{t}</span>
        ) : (
          <Box
            as="span"
            key={t}
            background="success-soft"
            paddingInline="space-4"
            borderRadius="4"
            className="[overflow-wrap:anywhere]"
          >
            <strong>+&nbsp;{t}</strong>
          </Box>
        )
      )}
      {(now ?? [])
        .filter((t) => !after.has(t))
        .map((t) => (
          <Box
            as="span"
            key={t}
            background="danger-soft"
            paddingInline="space-4"
            borderRadius="4"
            className="[overflow-wrap:anywhere]"
          >
            <s>−&nbsp;{t}</s>
          </Box>
        ))}
    </HStack>
  );
}

function Versjoner({
  next,
  table,
}: {
  next: MCPServerSpec;
  table?: { before?: { spec?: MCPServerSpec; heading: string }; after: string; label: string };
}) {
  const before = table?.before;
  const now = specRows(before?.spec);
  const rows = specRows(next);
  // The approver checks the ROS link even when it is unchanged, so it stays in the list.
  const keep = (k: string) => k === "Lenke til ROS";
  const unchanged = before ? rows.filter(([k, v], i) => v === now[i][1] && !keep(k)).map(([k]) => k.toLowerCase()) : [];
  const tools = <ToolDiff now={before?.spec?.allowedTools} next={next.allowedTools} />;
  const details = (
    <VStack as="dl" gap="space-12">
      {rows.map(([k, v], i) => {
        const previous = now[i][1];
        if (before && v === previous && !keep(k)) return null;
        return (
          <div key={k}>
            <BodyShort as="dt" size="small">
              {k}
            </BodyShort>
            <BodyShort as="dd" className="[overflow-wrap:anywhere]">
              {table && k === "Verktøy" && (before || v !== "–") ? (
                tools
              ) : (
                <>
                  {before && previous !== "–" && previous !== v && (
                    <>
                      <s>{previous}</s>
                      {" → "}
                    </>
                  )}
                  <strong>{before && v === "–" ? (previous === "–" ? "Uendret" : "Fjernet") : v}</strong>
                </>
              )}
            </BodyShort>
          </div>
        );
      })}
    </VStack>
  );
  if (!table) return details;

  return (
    <>
      <Show below="md">
        <Box background="default" borderWidth="1" borderColor="neutral-subtle" borderRadius="12" padding="space-16">
          <VStack gap="space-12">
            {unchanged.length < rows.length && details}
            {unchanged.length > 0 && <BodyShort size="small">Uendret: {unchanged.join(", ")}.</BodyShort>}
          </VStack>
        </Box>
      </Show>
      <Hide below="md">
        <FleetTable aria-label={table.label}>
          <Table.Header>
            <Table.Row>
              <Table.HeaderCell scope="col" className="w-44">
                Felt
              </Table.HeaderCell>
              {before && (
                <Table.HeaderCell scope="col" className="whitespace-nowrap">
                  {before.heading}
                </Table.HeaderCell>
              )}
              <Table.HeaderCell scope="col" className="whitespace-nowrap">
                {table.after}
              </Table.HeaderCell>
            </Table.Row>
          </Table.Header>
          <Table.Body>
            {rows.map(([k, v], i) => {
              const previous = now[i][1];
              let value: ReactNode = v;
              if (k === "Verktøy" && (before || v !== "–")) value = tools;
              else if (before && v === previous) value = "Uendret";
              else if (before && v === "–") value = "Fjernet";
              return (
                <Table.Row key={k}>
                  <Table.HeaderCell scope="row" className="whitespace-nowrap">
                    {k}
                  </Table.HeaderCell>
                  {before && <Table.DataCell className="[overflow-wrap:anywhere]">{previous}</Table.DataCell>}
                  <Table.DataCell className="[overflow-wrap:anywhere]">{value}</Table.DataCell>
                </Table.Row>
              );
            })}
          </Table.Body>
        </FleetTable>
      </Hide>
    </>
  );
}

function ServerActions({
  server,
  me,
  myName,
  approver = false,
  owner = false,
  expired = false,
}: {
  server: MCPServer;
  me?: string;
  myName?: string;
  approver?: boolean;
  /** In the server's team: only then «Send inn på nytt» shows, since /endre is the team's own. */
  owner?: boolean;
  expired?: boolean;
}) {
  const approve = useFleetPost("approve");
  const { namespace, name } = server.metadata;
  const pending = server.status.pending;
  const ownVersion = !!me && !!pending?.submittedBy?.self;
  const ids = (
    <>
      <input type="hidden" name="namespace" value={namespace} />
      <input type="hidden" name="name" value={name} />
    </>
  );
  // fleet-control answers 410 on an expired version, so no approve button; the owner team sends a new one.
  if (pending?.contentHash && expired)
    return (
      <Box background="default" borderWidth="1" borderColor="warning" borderRadius="12" padding="space-20">
        <VStack gap="space-8">
          <Heading level="2" size="medium">
            Versjon {pending.generation} er utløpt
          </Heading>
          <BodyShort>
            Fristen for å godkjenne versjonen er ute, så team copilot kan ikke godkjenne den. {namespace} må sende inn
            versjonen på nytt.
          </BodyShort>
          {owner && (
            <Button
              as={NextLink}
              href={`/fleet/mcp-servere/${namespace}/${name}/endre`}
              variant="secondary"
              size="small"
              className="self-start"
              role="link"
            >
              Send inn på nytt
            </Button>
          )}
        </VStack>
      </Box>
    );
  return pending?.contentHash ? (
    <Box background="default" borderWidth="1" borderColor="warning" borderRadius="12" padding="space-20">
      <VStack gap="space-12" align={{ xs: "stretch", md: "start" }}>
        <Heading level="2" size="medium">
          Versjon {pending.generation} venter
        </Heading>
        <BodyShort size="small">{APPROVAL_RULE}</BodyShort>
        <Stack direction={{ xs: "column", md: "row" }} gap="space-16 space-40">
          <HStack gap="space-8" align="center">
            <Initials name={ownVersion ? myName : undefined} />
            <VStack>
              <Detail>Sendt inn av</Detail>
              <BodyShort weight="semibold">
                {ownVersion
                  ? myName
                    ? `${myName} (deg)`
                    : "deg"
                  : pending.submittedBy
                    ? actorName(pending.submittedBy)
                    : "ingen person"}
              </BodyShort>
            </VStack>
          </HStack>
          <VStack>
            <Detail>Krever godkjenning fra</Detail>
            <BodyShort weight="semibold">{APPROVER}</BodyShort>
          </VStack>
        </Stack>
        {/* The UI only hides the button; fleet-control still decides, and a 403 is shown via route.ts. */}
        {!approver ? (
          <BodyShort>{ownVersion ? ownVersionText(pending.generation) : waitingText(pending.generation)}</BodyShort>
        ) : (
          <form onSubmit={approve.onSubmit}>
            <VStack gap="space-8" align={{ xs: "stretch", md: "start" }}>
              {ids}
              <input type="hidden" name="generation" value={pending.generation} />
              <input type="hidden" name="contentHash" value={pending.contentHash} />
              <ActionError error={approve.error} />
              <Button loading={approve.busy} className="w-full md:w-auto">
                Godkjenn versjon {pending.generation}
              </Button>
            </VStack>
          </form>
        )}
      </VStack>
    </Box>
  ) : null;
}

function Versions({
  server,
  events,
  generations,
  versionsTruncated,
  pendingExpired,
  owner,
}: {
  server: MCPServer;
  events: AuditEvent[];
  generations: Record<number, Generation>;
  versionsTruncated: boolean;
  pendingExpired: boolean;
  owner: boolean;
}) {
  const { publishedGeneration, pending } = server.status;
  const isRevoked = hasCondition(server, "Revoked");
  const current = hasCondition(server, "Published") && !isRevoked ? publishedGeneration : undefined;
  const rolledBack = events.find((e) => e.action === "rolled_back");
  const fetched = Object.keys(generations).map(Number);
  const last = Math.max(0, ...fetched, ...events.map((e) => e.generation ?? 0), server.metadata.generation ?? 0);
  const requested = Array.from({ length: last }, (_, i) => last - i);
  return (
    <VStack gap="space-8">
      <Heading level="2" size="medium">
        Versjoner
      </Heading>
      {versionsTruncated && (
        <BodyShort>Du kan lese innholdet i de 50 nyeste versjonene og i versjonen som er i bruk.</BodyShort>
      )}
      {requested.length === 0 ? (
        <BodyShort>Ingen versjon er publisert ennå.</BodyShort>
      ) : (
        <VStack as="ul" aria-label="Versjoner" gap="space-12">
          {requested.map((generation) => {
            const snapshot = generations[generation];
            const history = events.filter((event) => event.generation === generation);
            const publication = history.find((event) =>
              ["approved_published", "auto_published"].includes(event.action)
            );
            const rollback = history.find((event) => event.action === "rolled_back");
            const revoked =
              history.some((event) => event.action === "revoked") || (isRevoked && generation === publishedGeneration);
            const publishedEvent = publication ?? rollback;
            // Only a publication in the history proves a rollback target; the snapshot's approval is for the label.
            const published = !!publishedEvent;
            const event = publishedEvent ?? history.find((event) => event.action === "draft_submitted");
            const inUse = generation === current;
            const waiting = generation === pending?.generation;
            const reused = inUse && rolledBack?.generation === generation ? rolledBack : undefined;
            let status = "Ukjent status";
            if (revoked) status = "Avpublisert";
            else if (inUse) status = "I bruk";
            else if (waiting && pendingExpired) status = "Utløpt, må sendes inn på nytt";
            else if (waiting) status = "Venter på godkjenning";
            else if (published || snapshot?.approved) status = "Publisert tidligere";
            else if (snapshot?.imported || history.some((event) => event.action === "seed_published"))
              status = "Fra importen";
            else if (snapshot?.submitted) status = "Aldri publisert";
            const title = `Versjon ${generation}`;

            return (
              <VStack as="li" key={generation} gap="space-8">
                <ExpansionCard aria-label={title} size="small">
                  <ExpansionCard.Header className="[overflow-wrap:anywhere]">
                    <ExpansionCard.Title as="h3" size="small">
                      {title}{" "}
                      <Tag size="xsmall" variant={inUse ? "success" : "neutral"}>
                        {status}
                      </Tag>
                    </ExpansionCard.Title>
                    {event && event !== reused && (
                      <ExpansionCard.Description>
                        {ACTIONS[event.action]} {date(event.at)}
                        {event.actor && ` av ${actorName(event.actor)}`}
                      </ExpansionCard.Description>
                    )}
                    {reused && (
                      <ExpansionCard.Description>
                        Tatt i bruk igjen {date(reused.at)}
                        {reused.actor && ` av ${actorName(reused.actor)}`}
                        {reused.detail?.reason ? `: ${reused.detail.reason}` : ""}
                      </ExpansionCard.Description>
                    )}
                  </ExpansionCard.Header>
                  <ExpansionCard.Content>
                    {snapshot?.spec ? (
                      <Versjoner next={snapshot.spec} />
                    ) : (
                      <BodyShort>
                        {generation in generations
                          ? "Vi fikk ikke hentet innholdet i denne versjonen."
                          : "Innholdet i eldre versjoner hentes ikke på denne siden."}
                      </BodyShort>
                    )}
                  </ExpansionCard.Content>
                </ExpansionCard>
                {owner && published && !revoked && current !== undefined && generation < current && (
                  <UseVersion server={server} generation={generation} spec={snapshot?.spec} />
                )}
              </VStack>
            );
          })}
        </VStack>
      )}
    </VStack>
  );
}

function UseVersion({ server, generation, spec }: { server: MCPServer; generation: number; spec?: MCPServerSpec }) {
  const rollback = useFleetPost("rollback");
  return (
    <ConfirmForm
      onSubmit={rollback.onSubmit}
      heading={`Bruke versjon ${generation} igjen?`}
      question={
        <>
          <BodyLong>
            Versjonen blir publisert med en gang, uten ny godkjenning. Agentene får verktøyene og tilgangen i den
            versjonen.
          </BodyLong>
          {server.spec && spec ? (
            <Versjoner
              next={spec}
              table={{
                before: { spec: server.spec, heading: `I bruk (versjon ${server.status.publishedGeneration})` },
                after: `Valgt versjon (versjon ${generation})`,
                label: "Forskjellen mellom versjonen i bruk og den valgte versjonen",
              }}
            />
          ) : (
            <Alert variant="warning" size="small">
              Vi kunne ikke vise forskjellen mellom versjonene.
            </Alert>
          )}
        </>
      }
      confirm="Bruk denne versjonen"
      variant="secondary"
      busy={rollback.busy}
      fields={(formId) => (
        <Textarea
          label="Begrunnelse"
          description="Vises i historikken."
          name="reason"
          form={formId}
          maxLength={500}
          required
        />
      )}
    >
      <input type="hidden" name="namespace" value={server.metadata.namespace} />
      <input type="hidden" name="name" value={server.metadata.name} />
      <input type="hidden" name="fromGeneration" value={server.status.publishedGeneration} />
      <input type="hidden" name="generation" value={generation} />
      <ActionError error={rollback.error} />
    </ConfirmForm>
  );
}

function Unpublish({ server, owner }: { server: MCPServer; owner: boolean }) {
  const revoke = useFleetPost("revoke");
  const { namespace, name } = server.metadata;
  if (hasCondition(server, "Revoked"))
    return owner ? (
      <VStack gap="space-8" align="start">
        <Heading level="2" size="medium">
          Publiser igjen
        </Heading>
        <BodyLong>
          MCP-serveren er avpublisert. Send inn en ny versjon for å publisere den igjen. {CHANGE_RULE}
        </BodyLong>
        <Button as={NextLink} href={`/fleet/mcp-servere/${namespace}/${name}/endre`} variant="secondary">
          Publiser igjen
        </Button>
      </VStack>
    ) : null;
  if (!hasCondition(server, "Published")) return null;
  const registryOnly = isRegistryOnly(server.spec);
  const removal = "Oppføringen fjernes fra MCP-registeret.";
  return (
    <VStack gap="space-8">
      <Heading level="2" size="medium">
        Avpubliser MCP-serveren
      </Heading>
      <ConfirmForm
        onSubmit={revoke.onSubmit}
        heading={`Avpublisere ${name}?`}
        question={`${registryOnly ? removal : "Ingen kan bruke MCP-serveren etterpå, og agentene mister tilgangen."} For å publisere den igjen må dere sende inn en ny versjon som team copilot godkjenner.`}
        confirm="Avpubliser…"
        confirmModal="Avpubliser"
        busy={revoke.busy}
        fields={(formId) => (
          <>
            <Textarea
              label="Begrunnelse"
              description="Vises i historikken."
              name="reason"
              form={formId}
              maxLength={500}
              required
            />
            <input type="hidden" name="generation" value={server.status?.publishedGeneration ?? ""} form={formId} />
            <Checkbox name="block" form={formId}>
              Sperr denne versjonen for alltid. Den kan aldri sendes inn eller publiseres igjen.
            </Checkbox>
          </>
        )}
      >
        <BodyShort>
          {registryOnly ? removal : "URL-en slutter å svare. Agentene som bruker MCP-serveren, får feil."}
        </BodyShort>
        <BodyShort size="small">{namespace} og team copilot kan avpublisere. Det virker med en gang.</BodyShort>
        <input type="hidden" name="namespace" value={namespace} />
        <input type="hidden" name="name" value={name} />
        <ActionError error={revoke.error} />
      </ConfirmForm>
    </VStack>
  );
}
