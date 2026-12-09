import { BodyLong, BodyShort, Box, Button, Heading, HGrid, HStack, Tag, VStack } from "@navikt/ds-react";
import type { Metadata } from "next";
import { Accordion, AccordionContent, AccordionHeader, AccordionItem } from "@/components/aksel-accordion";
import NextLink from "next/link";
import type { ReactNode } from "react";
import { PilotServerCards, WhyGateway } from "@/components/mcp/blocks";
import { enableCommand } from "@/components/mcp/servers";
import { McpHeroDiagram } from "@/components/mcp-hero-diagram";
import { code, linkClass } from "@/components/nav-pilot/doc-page";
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
    text: "Bare verktøy teamet som eier serveren har godkjent, slipper gjennom. Andre kall stoppes i gatewayen.",
  },
  {
    title: "Ratelimit",
    text: "Gatewayen stopper kall når for mange kjører samtidig for én bruker. Grensen for kall per minutt setter serveren selv.",
  },
  { title: "Pause", text: "Vi kan stenge en server med en gang hvis noe går galt." },
  {
    title: "Logg",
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
    text: "Sandkasse per agentøkt, stengt for trafikk ut. Prøves ut først.",
  },
];

const VISION: { title: string; text: string }[] = [
  {
    title: "Ola starter en agentøkt i appen",
    text: "Appen starter en agentøkt gjennom jobb-API-et i fleet-control og får en jobb-ID. Agentøkten kjører i en egen sandkasse i fleet-runtime.",
  },
  {
    title: "Agenten spør teamets egen modell",
    text: "Først Vertex AI i teamets eget GCP-prosjekt. Nøkkelen legges på utenfor sandkassen, så agenten ser den aldri.",
  },
  {
    title: "Agenten søker i Dolly gjennom fleet-gateway",
    text: "fleet-control sier hva agentprofilen har lov til. Dolly lager bare syntetiske testpersoner.",
  },
  { title: "Ola godkjenner bestillingen", text: "Å bestille er skriving. Appen spør Ola, og agentøkten venter." },
  {
    title: "Agenten bestiller gjennom fleet-gateway",
    text: "fleet-gateway sjekker godkjenningen. Agentøkten avsluttes, og resultatet kommer som et artefakt.",
  },
];

// Source: modelcontextprotocol.io/extensions/overview, read 9 December 2026.
const EXTENSIONS_SOURCE = "https://modelcontextprotocol.io/extensions/overview";
const EXTENSIONS: { name: string; text: string; fleet: string }[] = [
  {
    name: "MCP Tasks",
    text: "Lange jobber som kjører i bakgrunnen. Agenten kan sjekke status, gi svar underveis og hente resultatet senere. Planlagt inn i selve MCP.",
    fleet: "Støttes ikke ennå",
  },
  {
    name: "Skills over MCP",
    text: "En MCP-server kan dele ferdige arbeidsbeskrivelser (skills) med agenten, med filene som hører til.",
    fleet: "Av i fleet-gateway",
  },
  {
    name: "Events",
    text: "Agenten kan abonnere på hendelser i et system, for eksempel at en sak endrer seg, i stedet for å spørre igjen og igjen.",
    fleet: "Støttes ikke ennå",
  },
  {
    name: "Server Cards",
    text: "Klienten kan lese hva en MCP-server tilbyr før den kobler seg til.",
    fleet: "Støttes ikke ennå",
  },
];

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
        paddingBlock={{ xs: "space-24", md: "space-32" }}
        paddingInline={{ xs: "space-16", sm: "space-20", md: "space-32" }}
      >
        <VStack gap={{ xs: "space-32", md: "space-48" }}>
          <VStack as="section" gap="space-24">
            <Tag variant="alt1" size="small" className="self-start">
              Pilot
            </Tag>
            <HGrid columns={{ xs: 1, lg: "3fr 2fr" }} gap={{ xs: "space-24", lg: "space-40" }} align="start">
              <VStack gap="space-16" align="start">
                <Heading size="large" level="1">
                  Navs MCP-servere, én innlogging
                </Heading>
                <BodyLong size="large">
                  MCP (Model Context Protocol) er en åpen standard for hvordan en KI-assistent kaller verktøy og henter
                  data i andre systemer. Spør du GitHub Copilot om en kode i kodeverket, slår assistenten den opp i Navs
                  kodeverk, så du slipper å lime inn svaret selv. Du logger inn én gang med Nav-kontoen.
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
                    <BodyShort>
                      Kall til serverne i piloten går gjennom fleet-gateway. Serveren får et token laget for akkurat den
                      serveren, aldri ditt eget. Agenten kan aldri mer enn brukeren, modellen ser aldri tokenet, og
                      hvert kall logges.
                    </BodyShort>
                  </VStack>
                </Box>
              </VStack>
            </HGrid>
            <McpHeroDiagram />
          </VStack>

          <Section title="Hvorfor det betyr noe" id="hvorfor">
            <BodyLong className="max-w-2xl">
              Uten MCP kopierer du data mellom systemer og KI-assistenten. Med MCP får agenten kontrollert tilgang til
              Navs verktøy og data, med din tilgang, og kan aldri mer enn du kan. Team copilot og fleet-gateway står for
              godkjenning, logg og tilgang, og teamet som eier MCP-serveren, bestemmer hvilke verktøy som slippes
              gjennom.
            </BodyLong>
          </Section>

          <Section title="Slik virker det" id="slik-virker-det">
            <BodyLong className="max-w-2xl">
              Du ber KI-assistenten om noe, for eksempel i GitHub Copilot, OpenCode eller Copilot CLI. Assistenten
              sender et verktøykall til fleet-gateway, som sjekker hvem du er og om verktøyet er godkjent, logger kallet
              og sender det videre. MCP-serveren gjør kallet mot teamets system og sender svaret tilbake. Animasjonen
              øverst viser denne flyten.
            </BodyLong>
          </Section>

          <Section title="Gjør dette" id="gjor-dette">
            <VStack gap="space-8" className="max-w-2xl">
              <Heading size="small" level="3">
                Bruke en MCP-server
              </Heading>
              <BodyLong>
                Koble til naisdevice, og velg en server i{" "}
                <NextLink href="/verktoy" className={linkClass}>
                  verktøykatalogen
                </NextLink>
                . Legg inn adressen i Copilot CLI eller OpenCode, så starter innloggingen selv. Eller kjør{" "}
                <code className={code}>{enableCommand("kodeverk")}</code>. Første gang logger du inn med Nav-kontoen i
                Entra ID og godkjenner klienten. Deretter ser agenten verktøyene til serveren og bruker dem med din
                tilgang. Les mer i{" "}
                <NextLink href="/mcp/bruke" className={linkClass}>
                  Bruke MCP
                </NextLink>{" "}
                og se{" "}
                <NextLink href="/mcp/fleet-gateway" className={linkClass}>
                  serverne i piloten
                </NextLink>
                .
              </BodyLong>
            </VStack>
            <VStack gap="space-8" className="max-w-2xl">
              <Heading size="small" level="3">
                Tilby en MCP-server
              </Heading>
              <BodyLong>
                La resten av Nav bruke MCP-serveren til teamet ditt, uten å bygge innlogging selv. Serveren følger{" "}
                <NextLink href="/mcp/tilby-server/retningslinjer" className={linkClass}>
                  retningslinjene for MCP-servere
                </NextLink>
                : protokoll 2026-07-28 og sjekk av tokenet med Texas. Dere slipper inn fleet-gateway i{" "}
                <code className={code}>accessPolicy.inbound</code>, ber om en rute i fleet-gateway og tester i dev før
                prod. Bruk{" "}
                <NextLink href="/mcp/tilby-server#sjekkliste" className={linkClass}>
                  sjekklisten før dere ber om en rute
                </NextLink>
                . Veiledningen står i{" "}
                <NextLink href="/mcp/tilby-server" className={linkClass}>
                  Tilby en MCP-server
                </NextLink>
                , og{" "}
                <NextLink href="/mcp/tilby-server/retningslinjer#eksempler" className={linkClass}>
                  maler, samsvarstesten mcp-compliance og GitHub Action-en
                </NextLink>{" "}
                ligger i retningslinjene.
              </BodyLong>
            </VStack>
          </Section>

          <Section title="Slik er det sikret" id="sikret">
            <BodyLong className="max-w-2xl">
              Dette kjører i dag. Agenten kan aldri mer enn brukeren, og modellen ser aldri tokenet.{" "}
              {SECURITY.slice(0, 3)
                .map((x) => x.text)
                .join(" ")}
            </BodyLong>
            <BodyLong className="max-w-2xl">
              {SECURITY.slice(3)
                .map((x) => x.text)
                .join(" ")}
            </BodyLong>
          </Section>

          <Section title="Et blikk fremover: MCP-utvidelser" id="utvidelser">
            <BodyLong className="max-w-2xl">
              Utvidelser er valgfrie tillegg til MCP. Disse er under arbeid i MCP. Vi lover ingenting om når eller om
              Fleet tar dem i bruk.
            </BodyLong>
            <HGrid columns={{ xs: 1, md: 2 }} gap="space-16">
              {EXTENSIONS.map((e) => (
                <Box key={e.name} borderWidth="1" borderColor="neutral-subtle" borderRadius="12" padding="space-20">
                  <VStack gap="space-8" align="start">
                    <HStack gap="space-8" align="center">
                      <Heading size="small" level="3">
                        {e.name}
                      </Heading>
                      <Tag variant="warning" size="small">
                        Beta
                      </Tag>
                    </HStack>
                    <BodyShort>{e.text}</BodyShort>
                    <BodyShort size="small" textColor="subtle">
                      Fleet: {e.fleet}
                    </BodyShort>
                  </VStack>
                </Box>
              ))}
            </HGrid>
            <BodyShort size="small" textColor="subtle">
              Kilde:{" "}
              <a href={EXTENSIONS_SOURCE} className={linkClass}>
                modelcontextprotocol.io/extensions/overview
              </a>
              , lest 9. desember 2026.
            </BodyShort>
          </Section>

          <Section title="Mer detaljer" id="detaljer">
            <Accordion>
              <AccordionItem>
                <AccordionHeader>Hvorfor gateway</AccordionHeader>
                <AccordionContent>
                  <WhyGateway />
                </AccordionContent>
              </AccordionItem>
              <AccordionItem>
                <AccordionHeader>MCP-servere i Nav</AccordionHeader>
                <AccordionContent>
                  <VStack gap="space-16">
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
                  </VStack>
                </AccordionContent>
              </AccordionItem>
              <AccordionItem>
                <AccordionHeader>Status for Fleet</AccordionHeader>
                <AccordionContent>
                  <VStack gap="space-16">
                    <BodyLong>
                      Fleet er modulene Nav bygger for å kjøre og styre KI-agenter og verktøykall trygt.
                    </BodyLong>
                    <HGrid columns={{ xs: 1, md: 3 }} gap="space-16">
                      {FLEET.map((f) => (
                        <Box
                          key={f.name}
                          borderWidth="1"
                          borderColor="neutral-subtle"
                          borderRadius="12"
                          padding="space-20"
                        >
                          <VStack gap="space-8" align="start">
                            <Tag variant={f.variant} size="small">
                              {f.status}
                            </Tag>
                            <Heading size="small" level="3">
                              {f.name}
                            </Heading>
                            <BodyShort>{f.text}</BodyShort>
                          </VStack>
                        </Box>
                      ))}
                    </HGrid>
                  </VStack>
                </AccordionContent>
              </AccordionItem>
              <AccordionItem>
                <AccordionHeader>Dit vi vil</AccordionHeader>
                <AccordionContent>
                  <VStack gap="space-16">
                    <HStack gap="space-8" align="center">
                      <BodyShort>Ett spørsmål, fem steg.</BodyShort>
                      <Tag variant="warning" size="small">
                        Eksempel · forslag
                      </Tag>
                    </HStack>
                    <ol className="mcp-steps">
                      {VISION.map((v) => (
                        <li key={v.title}>
                          <strong>{v.title}.</strong> {v.text}
                        </li>
                      ))}
                    </ol>
                  </VStack>
                </AccordionContent>
              </AccordionItem>
            </Accordion>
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
          </Section>
        </VStack>
      </Box>
    </main>
  );
}
