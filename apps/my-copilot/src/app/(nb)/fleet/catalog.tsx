"use client";

import { useState, type ReactNode } from "react";
import NextLink from "next/link";
import {
  Alert,
  BodyLong,
  Box,
  BodyShort,
  Detail,
  Heading,
  HGrid,
  Hide,
  HStack,
  Link,
  List,
  Select,
  Show,
  Table,
  Tag,
  TextField,
  VStack,
} from "@navikt/ds-react";
import { ExternalLinkIcon } from "@navikt/aksel-icons";
import type { CatalogEntry } from "@/lib/fleet-control";
import { isName, refKey } from "@/lib/fleet-names";
import { accessLabel, consumerHint, openAllowed, registryRunLabel } from "@/lib/fleet-wizard";
import { CardList, FleetTable, SERVER_GROUPS } from "./fleet-ui";
import { AdminFilters, searchFilterChip } from "@/components/admin/admin-filters";

const NAIS_CONSOLE = "https://console.nav.cloud.nais.io/";

// Datakategori is the risk level. An unknown value is shown as it is.
const CATEGORY: Record<string, { label: string; variant: "success" | "info" | "warning" }> = {
  Aapen: { label: "Åpne data", variant: "success" },
  Intern: { label: "Interne data", variant: "info" },
  Fortrolig: { label: "Fortrolige data", variant: "warning" },
};

export function CategoryTag({ category }: { category?: string }) {
  if (!category) return <>–</>;
  const c = CATEGORY[category] ?? { label: category, variant: "info" as const };
  return (
    <Tag size="small" variant={c.variant} className="whitespace-nowrap">
      {c.label}
    </Tag>
  );
}

/** Published MCP servers from every team, with search and a filter by data category. */
export function Catalog({ entries }: { entries: CatalogEntry[] }) {
  const [query, setQuery] = useState("");
  const [category, setCategory] = useState("");
  const q = query.trim().toLowerCase();
  const shown = entries.filter(
    (e) =>
      (!category || e.spec.dataCategory === category) &&
      (!q ||
        [e.metadata.namespace, e.metadata.name, ...(e.spec.allowedTools ?? [])].join(" ").toLowerCase().includes(q))
  );
  return (
    <section aria-label="Katalog">
      <VStack gap="space-16">
        {entries.length === 0 ? (
          <BodyShort>Ingen MCP-servere er publisert ennå.</BodyShort>
        ) : (
          <>
            <AdminFilters
              chips={[
                ...searchFilterChip(query, () => setQuery("")),
                ...(category
                  ? [{ id: "category", label: CATEGORY[category].label, onRemove: () => setCategory("") }]
                  : []),
              ]}
            >
              <HGrid columns={{ xs: 1, md: "1fr 14rem" }} gap="space-16" align="end">
                <TextField
                  label="Søk"
                  placeholder="Navn, verktøy eller team"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                />
                <Select label="Datakategori" value={category} onChange={(e) => setCategory(e.target.value)}>
                  <option value="">Alle</option>
                  {Object.entries(CATEGORY).map(([value, c]) => (
                    <option key={value} value={value}>
                      {c.label}
                    </option>
                  ))}
                </Select>
              </HGrid>
            </AdminFilters>
            <BodyShort size="small" aria-live="polite">
              Viser {shown.length} av {entries.length}
            </BodyShort>
            {shown.length === 0 && <BodyShort>Ingen MCP-servere passer filtrene.</BodyShort>}
          </>
        )}
        {Object.values(SERVER_GROUPS).map(({ registryOnly, label, description }) => {
          const group = shown.filter((entry) => !entry.status.route === registryOnly);
          return (
            <VStack key={label} gap="space-8">
              <Heading level="2" size="medium">
                {label}
              </Heading>
              <BodyShort>{description}</BodyShort>
              {group.length > 0 && (
                <>
                  <Show below="md">
                    <CardList
                      label={label}
                      items={group.map((e) => ({
                        key: refKey(e.metadata),
                        title: (
                          <Link as={NextLink} href={`/fleet/mcp-servere/${refKey(e.metadata)}`}>
                            <strong>{e.metadata.name}</strong>
                          </Link>
                        ),
                        aside: <CategoryTag category={e.spec.dataCategory} />,
                        lines: [
                          e.status.route ? (
                            <Detail key="r" as="code">
                              {e.status.route.path}
                            </Detail>
                          ) : (
                            <Detail key="r">{registryRunLabel(e.spec.registry)}</Detail>
                          ),
                          <Detail key="o">Team: {e.metadata.namespace}</Detail>,
                          ...(registryOnly
                            ? []
                            : [<Detail key="a">Tilgang: {accessLabel(e.spec.consumerAccess)}</Detail>]),
                        ],
                      }))}
                    />
                  </Show>
                  <Hide below="md">
                    <FleetTable aria-label={label}>
                      <Table.Header>
                        <Table.Row>
                          <Table.HeaderCell scope="col">MCP-server</Table.HeaderCell>
                          <Table.HeaderCell scope="col">Team</Table.HeaderCell>
                          <Table.HeaderCell scope="col">Datakategori</Table.HeaderCell>
                          {!registryOnly && <Table.HeaderCell scope="col">Tilgang</Table.HeaderCell>}
                        </Table.Row>
                      </Table.Header>
                      <Table.Body>
                        {group.map((e) => (
                          <Table.Row key={refKey(e.metadata)}>
                            <Table.DataCell>
                              <VStack>
                                <Link as={NextLink} href={`/fleet/mcp-servere/${refKey(e.metadata)}`}>
                                  {e.metadata.name}
                                </Link>
                                {e.status.route ? (
                                  <Detail as="code">{e.status.route.path}</Detail>
                                ) : (
                                  <Detail>{registryRunLabel(e.spec.registry)}</Detail>
                                )}
                              </VStack>
                            </Table.DataCell>
                            <Table.DataCell>{e.metadata.namespace}</Table.DataCell>
                            <Table.DataCell>
                              <CategoryTag category={e.spec.dataCategory} />
                            </Table.DataCell>
                            {!registryOnly && <Table.DataCell>{accessLabel(e.spec.consumerAccess)}</Table.DataCell>}
                          </Table.Row>
                        ))}
                      </Table.Body>
                    </FleetTable>
                  </Hide>
                </>
              )}
            </VStack>
          );
        })}
      </VStack>
    </section>
  );
}

export type TeamSummary = { team: string; servers: number; pending: number };

/** Shown when a person in several teams has not picked one yet. */
export function TeamChooser({ teams, last }: { teams: TeamSummary[]; last?: string }) {
  return (
    <VStack gap="space-24">
      <Box background="default" borderWidth="1" borderColor="neutral-subtle" borderRadius="12">
        <VStack as="ul" aria-label="Teamene dine">
          {teams.map((t, i) => (
            <Box
              as="li"
              key={t.team}
              paddingBlock="space-16"
              paddingInline="space-24"
              borderWidth={i ? "1 0 0 0" : "0"}
              borderColor="neutral-subtle"
            >
              <HStack gap="space-16" justify="space-between" align="center">
                <VStack gap="space-4">
                  <Link as={NextLink} href={`/fleet?team=${t.team}`} underline={false}>
                    <strong>{t.team}</strong>
                  </Link>
                  <BodyShort size="small">
                    {t.servers === 1 ? "1 MCP-server" : `${t.servers} MCP-servere`}
                    {t.pending > 0 && ` · ${t.pending} venter på godkjenning`}
                  </BodyShort>
                </VStack>
                {t.team === last && <BodyShort size="small">Sist brukt</BodyShort>}
              </HStack>
            </Box>
          ))}
        </VStack>
      </Box>
      <BodyShort>
        Bare ett team? Da kommer du rett til teamet. Ingen team? Da ser du{" "}
        <Link as={NextLink} href="/fleet/katalog">
          katalogen og Kom i gang
        </Link>
        .
      </BodyShort>
    </VStack>
  );
}

/** A ?team= that is not one of the person's teams. Only a valid team name is echoed. */
export function UnknownTeam({ team }: { team: string }) {
  return (
    <Alert variant="info">
      <BodyLong>
        {isName(team) ? `Du er ikke med i ${team}.` : "Du er ikke med i det teamet."}{" "}
        <Link as={NextLink} href="/fleet?team=">
          Velg et av teamene dine
        </Link>
      </BodyLong>
    </Alert>
  );
}

const Chip = ({ children, accent = false }: { children: ReactNode; accent?: boolean }) => (
  <Box
    background={accent ? "info-soft" : "default"}
    borderWidth="1"
    borderColor={accent ? "info" : "neutral-subtle"}
    borderRadius="8"
    paddingBlock="space-8"
    paddingInline="space-16"
  >
    {children}
  </Box>
);

export function NoTeam() {
  return (
    <Box background="default" borderWidth="1" borderColor="info" borderRadius="12" padding="space-24">
      <VStack gap="space-16">
        <VStack gap="space-8">
          <Heading level="2" size="medium">
            Kom i gang
          </Heading>
          <BodyLong>
            Du er ikke med i et team i Nais ennå. Du kan se katalogen, men bare et team kan registrere MCP-servere og få
            tilgang.
          </BodyLong>
        </VStack>
        <Heading level="3" size="small">
          Slik henger det sammen
        </Heading>
        <HStack gap="space-8" align="center" wrap>
          <Chip>
            <strong>KI-agent (konsumentteam)</strong>
          </Chip>
          <span aria-hidden>→</span>
          <Chip accent>
            <VStack>
              <strong>fleet-gateway</strong>
              <Detail as="code">/mcp/&lt;team&gt;/&lt;navn&gt;</Detail>
            </VStack>
          </Chip>
          <span aria-hidden>→</span>
          <Chip>
            <strong>MCP-server (team)</strong>
          </Chip>
        </HStack>
        <HStack gap="space-8" wrap>
          <Chip>Fleet: hvilke team får kalle hva</Chip>
          <Chip>Godkjenning: team copilot</Chip>
        </HStack>
        <Heading level="3" size="small">
          Gjør dette
        </Heading>
        <List as="ol">
          <List.Item>
            Bli med i teamet ditt i <Link href={NAIS_CONSOLE}>Nais Console</Link>.
          </List.Item>
          <List.Item>Kom tilbake hit. Du blir sendt rett til teamet ditt.</List.Item>
          <List.Item>Registrer en MCP-server, eller be teamet bak en MCP-server om tilgang.</List.Item>
        </List>
      </VStack>
    </Box>
  );
}

const askOwner = (owner: string) =>
  `${owner} får forespørselen under «Til godkjenning» og godkjenner tilgangen, eller sier nei.`;

/** Step 2 of «Be om tilgang», by the level. Mirrors levelCovers: above Intern every profile waits for the owner. */
function accessStep(owner: string, access?: string, dataCategory?: string) {
  if (!openAllowed(dataCategory) || (access !== "Open" && access !== "ApproveWrites")) return askOwner(owner);
  if (access === "Open") return `Agentprofilen får tilgang uten at ${owner} godkjenner.`;
  return `Bruker agentprofilen bare verktøy med risikonivået «Leser», får den tilgang uten godkjenning. Ellers: ${askOwner(owner)}`;
}

/** Status, route and facts under the H1 of another team's MCP server. */
export function EntryHeader({ entry }: { entry: CatalogEntry }) {
  const tools = entry.spec.allowedTools?.length ?? 0;
  const owner = entry.metadata.namespace;
  return (
    <VStack gap="space-8">
      {entry.status.route && (
        <Detail as="code" className="[overflow-wrap:anywhere]">
          {entry.status.route.path}
        </Detail>
      )}
      <HStack gap="space-16" wrap align="center">
        <BodyShort size="small">{(entry.status.route ? SERVER_GROUPS.fleet : SERVER_GROUPS.registry).label}</BodyShort>
        <BodyShort size="small">Team: {owner}</BodyShort>
        <BodyShort size="small">
          {entry.status.route ? `${tools} verktøy` : registryRunLabel(entry.spec.registry)}
        </BodyShort>
        {entry.spec.dataCategory && (
          <BodyShort size="small">{CATEGORY[entry.spec.dataCategory]?.label ?? entry.spec.dataCategory}</BodyShort>
        )}
      </HStack>
    </VStack>
  );
}

/** What another team sees of an MCP server: the catalogue entry, no drafts, history or actions. */
export function ServerReadOnly({
  entry,
  myTeams = [],
  grafanaUrl,
}: {
  entry: CatalogEntry;
  myTeams?: string[];
  grafanaUrl?: string;
}) {
  if (!entry.status.route) return <BodyShort>{SERVER_GROUPS.registry.description}</BodyShort>;
  const owner = entry.metadata.namespace;
  const docs = new Map((entry.spec.tools ?? []).map((t) => [t.name, t.description]));
  const tools = entry.spec.allowedTools ?? [];
  const consumers = entry.status.consumers ?? [];
  const mine = consumers.filter((c) => myTeams.includes(c.namespace));
  return (
    <VStack gap="space-24">
      <Alert variant="info">
        {mine.length > 0
          ? `Teamet ditt har tilgang gjennom ${mine.map((c) => c.name).join(", ")}. `
          : myTeams.length > 0
            ? `Teamet ditt (${myTeams.join(", ")}) er ikke konsument av denne MCP-serveren. `
            : ""}
        {owner} bestemmer hvem som får tilgang. Utkast, historikk og handlinger ser bare {owner}.
      </Alert>
      <VStack gap="space-4">
        <Heading level="2" size="medium">
          Tilgang for andre team: {accessLabel(entry.spec.consumerAccess)}
        </Heading>
        <BodyShort>{consumerHint(entry.spec.consumerAccess, entry.spec.dataCategory)}</BodyShort>
      </VStack>
      <VStack gap="space-8">
        <Heading level="2" size="medium">
          Verktøy
        </Heading>
        {tools.length === 0 ? (
          <BodyShort>{owner} har ikke oppgitt verktøy.</BodyShort>
        ) : (
          <Box background="default" borderWidth="1" borderColor="neutral-subtle" borderRadius="12">
            <VStack as="ul" aria-label="Verktøy">
              {tools.map((t, i) => (
                <Box
                  as="li"
                  key={t}
                  paddingBlock="space-12"
                  paddingInline="space-20"
                  borderWidth={i ? "1 0 0 0" : "0"}
                  borderColor="neutral-subtle"
                >
                  <code className="[overflow-wrap:anywhere]">{t}</code>
                  {docs.get(t) && <BodyShort size="small">{docs.get(t)}</BodyShort>}
                </Box>
              ))}
            </VStack>
          </Box>
        )}
      </VStack>
      {grafanaUrl && (
        <BodyShort>
          <Link href={grafanaUrl} target="_blank" rel="noopener noreferrer">
            Se bruk i Grafana <ExternalLinkIcon fontSize="1rem" title="åpnes i ny fane" />
          </Link>
        </BodyShort>
      )}
      <VStack gap="space-8">
        <Heading level="2" size="medium">
          Konsumenter
        </Heading>
        {consumers.length === 0 ? (
          <BodyShort>Ingen agentprofiler har tilgang ennå.</BodyShort>
        ) : (
          <>
            <BodyShort>
              {mine.length > 0
                ? `Teamet ditt har tilgang gjennom ${mine.map((c) => c.name).join(", ")}.`
                : "Teamet ditt har ikke tilgang."}{" "}
              {new Set(consumers.filter((c) => !myTeams.includes(c.namespace)).map((c) => c.namespace)).size} andre team
              har tilgang.
            </BodyShort>
            <FleetTable aria-label="Agentprofiler med tilgang">
              <Table.Header>
                <Table.Row>
                  <Table.HeaderCell scope="col">Team</Table.HeaderCell>
                  <Table.HeaderCell scope="col">Agentprofil</Table.HeaderCell>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {consumers.map((c) => (
                  <Table.Row key={refKey(c)}>
                    <Table.DataCell>{c.namespace}</Table.DataCell>
                    <Table.DataCell>{c.name}</Table.DataCell>
                  </Table.Row>
                ))}
              </Table.Body>
            </FleetTable>
          </>
        )}
      </VStack>
      <section aria-labelledby="be-om-tilgang">
        <VStack gap="space-8">
          <Heading id="be-om-tilgang" level="2" size="medium">
            Be {owner} om tilgang
          </Heading>
          {myTeams.length === 0 ? (
            <BodyLong>
              Bare team kan få tilgang. Bli med i teamet ditt i <Link href={NAIS_CONSOLE}>Nais Console</Link> først.
            </BodyLong>
          ) : (
            <List as="ol" size="small">
              <List.Item>
                Legg til MCP-serveren og verktøyene dere trenger i en agentprofil i teamet ditt, og send den inn.
              </List.Item>
              <List.Item>{accessStep(owner, entry.spec.consumerAccess, entry.spec.dataCategory)}</List.Item>
              <List.Item>
                Har dere spørsmål først, finner dere kontaktinformasjon og Slack-kanalen til {owner} i{" "}
                <Link href={`${NAIS_CONSOLE}team/${owner}`}>Nais Console</Link>.
              </List.Item>
            </List>
          )}
        </VStack>
      </section>
    </VStack>
  );
}
