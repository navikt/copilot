import { BodyLong, BodyShort, Box, Button, Heading, HGrid, HStack, ReadMore, Tag, VStack } from "@navikt/ds-react";
import type { Metadata } from "next";
import { Accordion, AccordionContent, AccordionHeader, AccordionItem } from "@/components/aksel-accordion";
import NextLink from "next/link";
import type { ReactNode } from "react";
import { EntryCard, PilotServerCards, WhyGateway } from "@/components/mcp/blocks";
import { enableCommand } from "@/components/mcp/servers";
import { McpHeroDiagram } from "@/components/mcp-hero-diagram";
import { Bullets, code, linkClass } from "@/components/nav-pilot/doc-page";
import { getMcpServers } from "@/lib/mcp-registry";

export const metadata: Metadata = {
  title: "MCP i Nav",
  description:
    "Koble KI-assistenten din til MCP-servere fra Nav-team med én innlogging, eller tilby teamets egen server gjennom fleet-gateway.",
};

// Numbers from the MCP registry, as on /verktoy. getMcpServers returns [] when the registry is down.
async function registryStats() {
  const servers = await getMcpServers();
  if (servers.length === 0) return null;
  return {
    toolsPerServer: Object.fromEntries(servers.filter((s) => s.tools).map((s) => [s.serverId, s.tools!.length])),
    servers: servers.length,
    // Only a full total: while some servers have no tool list, the sum would undercount (#2604).
    tools: servers.every((s) => s.tools) ? servers.reduce((sum, s) => sum + s.tools!.length, 0) : 0,
    gateway: servers.filter((s) => s.remotes?.some((r) => r.url.includes("fleet-gateway."))).length,
  };
}

// The short label is what you see; screen readers get the long one.
function Stat({ value, label, long }: { value: number; label: string; long: string }) {
  return (
    <Box background="neutral-soft" borderRadius="12" padding="space-16">
      <span className="sr-only">{`${value} ${long}`}</span>
      <span aria-hidden>
        <BodyShort as="span" size="large" weight="semibold" className="mcp-stat-value">
          {value}
        </BodyShort>
        <BodyShort as="span" textColor="subtle" className="whitespace-nowrap">
          {label}
        </BodyShort>
      </span>
    </Box>
  );
}

const SECURITY: { title: string; text: string }[] = [
  {
    title: "Tilgang",
    text: "Gatewayen sjekker hvem du er og gir et eget token til akkurat denne serveren (OBO). Ditt eget token sendes aldri videre.",
  },
  {
    title: "Godkjente verktøy",
    text: "Bare verktøy eierteamet har godkjent, slipper gjennom. Andre kall stoppes i gatewayen.",
  },
  {
    title: "Ratelimit",
    text: "Gatewayen stopper kall når for mange kjører samtidig for én bruker. Grensen for kall per minutt setter serveren selv.",
  },
  { title: "Pause", text: "Vi kan stenge en server med en gang hvis noe går galt." },
  {
    title: "Revisjonslogg",
    text: "Hvert kall logges med Nav-ident, klient, rute, MCP-metode, verktøy, utfall og avgjørelse.",
  },
  {
    title: "Innlogging som utløper",
    // fleet-gateway: SESSION_IDLE_TIMEOUT 12h (sliding refresh), SESSION_ABSOLUTE_MAX_AGE 7d.
    text: "Innloggingen fornyes automatisk mens du bruker den, i opptil 7 dager. Bruker du den ikke på 12 timer, må du logge inn på nytt. Godkjenningen av klienten huskes i 30 dager per verktøy og server.",
  },
];

const FLEET: { name: string; status: string; variant: "success" | "info" | "neutral"; text: string }[] = [
  {
    name: "fleet-gateway",
    status: "Pilot i prod",
    variant: "success",
    text: "Tar imot verktøykall, sjekker dem og sender dem videre til serveren.",
  },
  {
    name: "fleet-control",
    status: "I dev",
    variant: "info",
    text: "Servere, ruter, verktøy og agentprofiler. Jobb-API: jobb-ID inn, artefakt ut. Skrive-API og godkjenning i dev.",
  },
  {
    name: "fleet-runtime",
    status: "Ikke bygget",
    variant: "neutral",
    text: "Sandkasse per agentjobb, stengt for trafikk ut. Prøves ut først.",
  },
];

const VISION: { title: string; text: string }[] = [
  {
    title: "Ola starter en jobb i appen",
    text: "Appen starter en agentjobb gjennom jobb-API-et i fleet-control og får en jobb-ID. Jobben kjører i en egen sandkasse i fleet-runtime.",
  },
  {
    title: "Agenten spør teamets egen modell",
    text: "Først Vertex AI i teamets eget GCP-prosjekt. Nøkkelen legges på utenfor sandkassen, så agenten ser den aldri.",
  },
  {
    title: "Agenten søker i Dolly gjennom fleet-gateway",
    text: "fleet-control sier hva agentprofilen har lov til. Dolly lager bare syntetiske testpersoner.",
  },
  { title: "Ola godkjenner bestillingen", text: "Å bestille er skriving. Appen spør Ola, og jobben venter." },
  {
    title: "Agenten bestiller gjennom fleet-gateway",
    text: "fleet-gateway sjekker godkjenningen. Jobben avsluttes, og resultatet kommer som et artefakt.",
  },
];

// Source: modelcontextprotocol.io/extensions/overview, read 9 December 2026.
const EXTENSIONS_SOURCE = "https://modelcontextprotocol.io/extensions/overview";
const EXTENSIONS: { name: string; text: string }[] = [
  {
    name: "MCP Tasks",
    text: "Lange jobber som kjører i bakgrunnen. Agenten kan sjekke status, gi svar underveis og hente resultatet senere. Beta, og planlagt inn i selve MCP.",
  },
  {
    name: "Skills over MCP",
    text: "En MCP-server kan dele ferdige arbeidsbeskrivelser (skills) med agenten, med filene som hører til. Beta.",
  },
  {
    name: "Events",
    text: "Agenten kan abonnere på hendelser i et system, for eksempel at en sak endrer seg, i stedet for å spørre igjen og igjen. Beta.",
  },
  {
    name: "Server Cards",
    text: "Klienten kan lese hva en MCP-server tilbyr før den kobler seg til. Beta.",
  },
];

function Details({ title, children }: { title: string; children: ReactNode }) {
  return (
    <ReadMore header={title} size="large">
      <VStack gap="space-16">{children}</VStack>
    </ReadMore>
  );
}

function Section({ title, children, id }: { title: string; children: ReactNode; id?: string }) {
  return (
    <VStack as="section" gap="space-16" id={id}>
      <Heading size="large" level="2">
        {title}
      </Heading>
      {children}
    </VStack>
  );
}

export default async function McpPage() {
  const stats = await registryStats();
  return (
    <main id="hovedinnhold" tabIndex={-1}>
      <Box
        className="max-w-6xl mx-auto"
        paddingBlock={{ xs: "space-24", md: "space-48" }}
        paddingInline={{ xs: "space-16", sm: "space-20", md: "space-32" }}
      >
        <VStack gap={{ xs: "space-40", md: "space-64" }}>
          <VStack as="section" gap="space-24">
            <Tag variant="alt1" size="small" className="self-start">
              Pilot
            </Tag>
            <HGrid columns={{ xs: 1, lg: "3fr 2fr" }} gap="space-40" align="start">
              <VStack gap="space-16" align="start">
                <Heading size="large" level="1">
                  Navs MCP-servere, én innlogging
                </Heading>
                <BodyLong size="large">
                  Koble KI-assistenten din til verktøyene i Nav. Du logger inn én gang med Nav-kontoen. MCP er en åpen
                  standard for hvordan en KI-assistent kaller verktøy og henter data.
                </BodyLong>
                <HStack gap="space-12">
                  <Button as="a" href="/mcp/bruke">
                    Bruke
                  </Button>
                  <Button as="a" href="/mcp/tilby-server" variant="secondary">
                    Tilby en server
                  </Button>
                </HStack>
              </VStack>
              <VStack gap="space-16">
                {stats ? (
                  <VStack gap="space-8">
                    <HGrid
                      columns={stats.tools > 0 ? 3 : 2}
                      gap="space-12"
                      role="group"
                      aria-label="Tall fra MCP-registeret"
                    >
                      <Stat value={stats.servers} label="servere" long="MCP-servere i registeret" />
                      {/* Hidden while some servers have no tool list (#2604). */}
                      {stats.tools > 0 && <Stat value={stats.tools} label="verktøy" long="verktøy i registeret" />}
                      <Stat value={stats.gateway} label="i gateway" long="servere bak fleet-gateway" />
                    </HGrid>
                    <BodyShort size="small" textColor="subtle">
                      Fra MCP-registeret, oppdatert hver time.
                    </BodyShort>
                  </VStack>
                ) : (
                  <BodyShort textColor="subtle">
                    Fant ikke MCP-registeret akkurat nå. Se serverne i piloten i{" "}
                    <NextLink href="/mcp/fleet-gateway#servere-i-piloten" className={linkClass}>
                      oversikten over fleet-gateway
                    </NextLink>
                    .
                  </BodyShort>
                )}
                <Box background="neutral-soft" borderRadius="12" padding="space-16">
                  <VStack gap="space-8">
                    <Heading size="xsmall" level="2">
                      Sikkerhet i korte trekk
                    </Heading>
                    <Bullets>
                      <li>Kall til serverne i piloten går gjennom fleet-gateway.</li>
                      <li>Serveren får et token laget for akkurat den serveren, aldri ditt eget.</li>
                      <li>Agenten kan aldri mer enn brukeren, og modellen ser aldri tokenet.</li>
                      <li>Hvert kall logges.</li>
                    </Bullets>
                  </VStack>
                </Box>
              </VStack>
            </HGrid>
          </VStack>

          <Section title="Kort fortalt" id="kort-fortalt">
            <BodyLong className="max-w-2xl">
              MCP (Model Context Protocol) er en felles måte for en KI-assistent å bruke verktøy og data i andre
              systemer. Eksempel: Du spør GitHub Copilot om en kode i kodeverket, og assistenten slår den opp i Navs
              kodeverk i stedet for at du limer inn svaret selv.
            </BodyLong>
          </Section>

          <Section title="Hvorfor det betyr noe" id="hvorfor">
            <Bullets>
              <li>
                Agenten får kontrollert tilgang til Navs verktøy og data. Du slipper å kopiere og lime mellom systemer.
              </li>
              <li>Agenten bruker din tilgang. Den kan aldri mer enn du kan.</li>
              <li>
                Team copilot og fleet-gateway står for godkjenning, logg og Tilgang. Teamet som eier MCP-serveren,
                bestemmer hvilke verktøy som slippes gjennom.
              </li>
            </Bullets>
          </Section>

          <Section title="Slik virker det" id="slik-virker-det">
            <ol className="mcp-steps">
              <li>Du ber KI-assistenten om noe, for eksempel i GitHub Copilot, OpenCode eller Copilot CLI.</li>
              <li>Assistenten sender et verktøykall til fleet-gateway.</li>
              <li>fleet-gateway sjekker hvem du er og om verktøyet er godkjent, logger kallet og sender det videre.</li>
              <li>MCP-serveren gjør kallet mot teamets system og sender svaret tilbake.</li>
            </ol>
            <McpHeroDiagram />
          </Section>

          <Section title="Gjør dette" id="gjor-dette">
            <ol className="mcp-steps">
              <li>
                Finn en server i{" "}
                <NextLink href="/verktoy" className={linkClass}>
                  verktøykatalogen
                </NextLink>
                .
              </li>
              <li>
                Koble klienten din til, se{" "}
                <NextLink href="/mcp/bruke" className={linkClass}>
                  Bruke MCP
                </NextLink>
                .
              </li>
              <li>Logg inn med Nav-kontoen første gang du bruker serveren.</li>
              <li>
                Vil teamet ditt tilby en server? Les{" "}
                <NextLink href="/mcp/tilby-server" className={linkClass}>
                  Tilby en MCP-server
                </NextLink>
                .
              </li>
            </ol>
          </Section>

          <Section title="Et blikk fremover: MCP-utvidelser" id="utvidelser">
            <HStack gap="space-8" align="center">
              <BodyShort>Utvidelser er valgfrie tillegg til MCP.</BodyShort>
              <Tag variant="warning" size="small">
                Under arbeid i MCP
              </Tag>
            </HStack>
            <Bullets>
              {EXTENSIONS.map((e) => (
                <li key={e.name}>
                  <strong>{e.name}:</strong> {e.text}
                </li>
              ))}
            </Bullets>
            <BodyLong className="max-w-2xl">
              Fleet støtter ikke disse ennå. fleet-gateway stopper Skills over MCP som standard. Vi lover ingenting om
              når eller om Fleet tar dem i bruk.
            </BodyLong>
            <BodyShort size="small" textColor="subtle">
              Kilde:{" "}
              <a href={EXTENSIONS_SOURCE} className={linkClass}>
                modelcontextprotocol.io, Extensions Overview
              </a>
              , lest 9. desember 2026.
            </BodyShort>
          </Section>

          <Section title="Mer detaljer" id="detaljer">
            <Details title="Hva du kan gjøre">
              <HGrid columns={{ xs: 1, md: 2 }} gap="space-24">
                <EntryCard
                  title="Bruke MCP"
                  intro="Bruk Navs MCP-servere fra klienten din."
                  href="/mcp/bruke"
                  cta="Koble til en klient"
                  level="3"
                >
                  <ol className="mcp-steps">
                    <li>
                      Koble til naisdevice, og velg en server i{" "}
                      <NextLink href="/verktoy" className={linkClass}>
                        verktøykatalogen
                      </NextLink>
                      .
                    </li>
                    <li>
                      Legg inn adressen i Copilot CLI eller OpenCode, så starter innloggingen selv. Eller kjør{" "}
                      <code className={code}>{enableCommand("kodeverk")}</code>.
                    </li>
                    <li>
                      Logg inn med Nav-kontoen i Entra ID og godkjenn klienten. Agenten ser verktøyene til serveren og
                      bruker dem med din tilgang.
                    </li>
                  </ol>
                  <NextLink href="/mcp/fleet-gateway" className={linkClass}>
                    Serverne i piloten
                  </NextLink>
                </EntryCard>
                <EntryCard
                  title="Tilby en MCP-server"
                  intro="La resten av Nav bruke MCP-serveren til teamet ditt. Dere slipper å bygge innlogging selv."
                  href="/mcp/tilby-server"
                  cta="Les veiledningen"
                  level="3"
                >
                  <ol className="mcp-steps">
                    <li>
                      Følg{" "}
                      <NextLink href="/mcp/tilby-server/retningslinjer" className={linkClass}>
                        retningslinjene for MCP-servere
                      </NextLink>
                      : protokoll 2026-07-28, sjekk av tokenet med Texas.
                    </li>
                    <li>
                      Slipp inn fleet-gateway i <code className={code}>accessPolicy.inbound</code>.
                    </li>
                    <li>
                      Be om en rute i fleet-gateway, og test i dev før prod. Bruk{" "}
                      <NextLink href="/mcp/tilby-server#sjekkliste" className={linkClass}>
                        sjekklisten før dere ber om en rute
                      </NextLink>
                      .
                    </li>
                  </ol>
                  <NextLink href="/mcp/tilby-server/retningslinjer#eksempler" className={linkClass}>
                    Maler, samsvarstesten mcp-compliance og GitHub Action-en
                  </NextLink>
                </EntryCard>
              </HGrid>
            </Details>

            <Details title="Hvorfor gateway">
              <WhyGateway level="3" />
            </Details>

            <Details title="MCP-servere i Nav">
              <PilotServerCards compact tools={stats?.toolsPerServer} />
              <BodyShort>
                <NextLink href="/mcp/fleet-gateway#servere-i-piloten" className={linkClass}>
                  Oppsett for hver server
                </NextLink>{" "}
                ·{" "}
                <NextLink href="/verktoy" className={linkClass}>
                  Alle MCP-servere i verktøykatalogen
                </NextLink>
              </BodyShort>
            </Details>

            <Details title="Slik er det sikret">
              <BodyLong className="max-w-2xl">
                Dette kjører i dag. Agenten kan aldri mer enn brukeren, og modellen ser aldri tokenet.
              </BodyLong>
              <Accordion>
                {SECURITY.map((s) => (
                  <AccordionItem key={s.title}>
                    <AccordionHeader>{s.title}</AccordionHeader>
                    <AccordionContent>{s.text}</AccordionContent>
                  </AccordionItem>
                ))}
              </Accordion>
            </Details>

            <Details title="Status for Fleet">
              <BodyLong className="max-w-2xl">
                Fleet er modulene Nav bygger for å kjøre og styre KI-agenter og verktøykall trygt.
              </BodyLong>
              <HGrid columns={{ xs: 1, md: 3 }} gap="space-16">
                {FLEET.map((f) => (
                  <Box key={f.name} borderWidth="1" borderColor="neutral-subtle" borderRadius="12" padding="space-20">
                    <VStack gap="space-8" align="start">
                      <Tag variant={f.variant} size="small">
                        {f.status}
                      </Tag>
                      <Heading size="small" level="4">
                        {f.name}
                      </Heading>
                      <BodyShort>{f.text}</BodyShort>
                    </VStack>
                  </Box>
                ))}
              </HGrid>
            </Details>

            <Details title="Dit vi vil">
              <HStack gap="space-8" align="center">
                <BodyShort>Ett spørsmål, fem steg.</BodyShort>
                <Tag variant="warning" size="small">
                  Eksempel · forslag
                </Tag>
              </HStack>
              <Accordion>
                {VISION.map((v, i) => (
                  <AccordionItem key={v.title}>
                    <AccordionHeader>{`${i + 1}. ${v.title}`}</AccordionHeader>
                    <AccordionContent>{v.text}</AccordionContent>
                  </AccordionItem>
                ))}
              </Accordion>
            </Details>
          </Section>

          <BodyShort textColor="subtle">
            Adresser, protokollversjoner og feilkoder står i{" "}
            <NextLink href="/mcp/referanse" className={linkClass}>
              referansen
            </NextLink>
            . Mer om gatewayen:{" "}
            <NextLink href="/mcp/fleet-gateway" className={linkClass}>
              fleet-gateway
            </NextLink>
            .
          </BodyShort>
        </VStack>
      </Box>
    </main>
  );
}
