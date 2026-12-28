import { BodyLong, BodyShort, Box, ReadMore, Tag, VStack } from "@navikt/ds-react";
import type { Metadata } from "next";
import NextLink from "next/link";
import type { ReactNode } from "react";
import { Table, TableBody, TableRow, TableDataCell, TableHeaderCell } from "@/components/aksel-table";
import { CodeBlock } from "@/components/code-block";
import { LinkableHeading } from "@/components/linkable-heading";
import { Bullets, DocPage, HeaderRow, code, linkClass } from "@/components/nav-pilot/doc-page";
import type { TocItem } from "@/components/table-of-contents";
import { OPENCODE_INSTALL } from "@/lib/install-commands";
import { ScrollRegion } from "@/components/scroll-region";

export const metadata: Metadata = {
  title: "Klienter",
  description:
    "Copilot CLI, opencode og pi: hva hver klient kan, hvordan nav-pilot håndhever Navs MCP-register i opencode, og hva som mangler.",
};

const TOC: TocItem[] = [
  { id: "velg-klient", label: "Velg klient og kjøremiljø" },
  { id: "stotte-klienter", label: "Klientene" },
  { id: "paritet", label: "Hva hver klient kan" },
  { id: "innstillinger", label: "Innstillinger per klient" },
  { id: "mcp-register", label: "Navs MCP-register" },
  { id: "uten-cplt", label: "Uten cplt" },
  { id: "opencode", label: "opencode" },
  { id: "copilot-cli", label: "Copilot CLI" },
  { id: "pi", label: "pi" },
  { id: "kjente-hull", label: "Kjente mangler i opencode" },
  { id: "github-klienter", label: "GitHubs egne klienter" },
];

const GH = "https://github.com/navikt/copilot";
const HOOKS_DOC = `${GH}/blob/main/cli/nav-pilot/docs/opencode-hooks.md`;
// OpenCode2TestedRange in cli/nav-pilot/internal/provider/opencode_policy.go
const OPENCODE2_RANGE = ">=2.0.24,<2.2";
const c = (s: string) => <code className={code}>{s}</code>;

const CLIENTS = [
  {
    name: "opencode",
    tag: { text: "Standard", variant: "info" as const },
    desc: "opencode med Copilot-abonnementet ditt. Den eneste klienten der hovedagenten kan kjøre i skyen og delegere jobber til en lokal modell.",
  },
  {
    name: "copilot",
    tag: { text: "Støttet", variant: "success" as const },
    desc: "GitHub Copilot CLI, i sandkassen cplt. Agentpakka virker også i VS Code, JetBrains og på github.com.",
  },
  {
    name: "pi",
    tag: { text: "Eksperimentell", variant: "warning" as const },
    desc: "pi i cplt, med skills, persona og AGENTS.md lagt inn ved oppstart. Mangler blant annet hooks.",
  },
];

// Parity with navikt/copilot#1022 as of 2026-09-28, with pi from pi_launch.go.
// "Ja" renders ✓, "Nei" –, "Ikke aktuelt" i.a.; anything else is shown as text.
const PARITY: { what: ReactNode; copilot: string; opencode: string; pi: string; note?: ReactNode }[] = [
  {
    what: "Maskering av hemmeligheter og fnr.",
    copilot: "Ja",
    opencode: "Ja",
    pi: "Nei",
    note: "Feiler maskeringen i opencode, holder nav-pilot verktøyresultatet tilbake.",
  },
  { what: "Merknad om prompt-injeksjon", copilot: "Ja", opencode: "Ja", pi: "Nei" },
  {
    what: "Loop guard i skysesjoner",
    copilot: "Ja",
    opencode: "Ja",
    pi: "Nei",
    note: "Stopper agenten når den gjentar seg.",
  },
  {
    what: "Gates og agentpakke-hooks",
    copilot: "Ja",
    opencode: "Ja",
    pi: "Nei",
    note: "I OpenCode ber nav-pilot om godkjenning for repoets gates og plugins samtidig. Se nav-pilot plugins.",
  },
  {
    what: <>{c("tools:")} i agentene</>,
    copilot: "Ja",
    opencode: "Ja",
    pi: "Nei",
    note: <>opencode får dem som permission per agent. MCP-verktøy og {c("task")} oversettes ikke.</>,
  },
  {
    what: "Navs MCP-register",
    copilot: "Ja",
    opencode: "Ja",
    pi: "Nei",
    note: "GitHub håndhever det i Copilot CLI, nav-pilot i opencode.",
  },
  {
    what: "Testet klientversjon",
    copilot: "Ikke aktuelt",
    opencode: "Ja",
    pi: "Nei",
    note: (
      <>
        opencode {c(OPENCODE2_RANGE)}. Utenfor dette advarer nav-pilot ved oppstart og i {c("nav-pilot doctor")}.
        opencode 1 starter ikke.
      </>
    ),
  },
  { what: "Deling slått av, oppdatering som varsel", copilot: "Ikke aktuelt", opencode: "Ja", pi: "Ikke aktuelt" },
  { what: "WSL2 på Windows", copilot: "Ja", opencode: "Ja", pi: "Nei" },
  {
    what: <>Sky + {c("local-worker")}</>,
    copilot: "Nei",
    opencode: "Ja",
    pi: "Nei",
    note: "Copilot CLI bruker enten en lokal modell eller en skymodell for hele sesjonen.",
  },
  {
    what: "Delegeringssperre",
    copilot: "Nei",
    opencode: "Ja",
    pi: "Nei",
    note: (
      <>
        Med {c("local_dispatch")} balanced eller aggressive stopper nav-pilot hovedagenten når den redigerer for mye
        selv.
      </>
    ),
  },
  {
    what: <>Egen LLM-server ({c("local_endpoint")})</>,
    copilot: "Ja",
    opencode: "Ja",
    pi: "Nei",
    note: "I Copilot CLI tar serveren hele sesjonen.",
  },
  {
    what: (
      <>
        {c("autopilot")}, {c("context_tier")}, {c("ask_user")}
      </>
    ),
    copilot: "Ja",
    opencode: "Nei",
    pi: "Nei",
    note: "nav-pilot advarer ved oppstart i opencode.",
  },
  { what: "Utvidelser (extensions)", copilot: "Ja", opencode: "Nei", pi: "Nei" },
];

// Flyttet fra docs/CLIENT-SUPPORT-MATRIX.md (sist sjekket 2026-06-30) mot
// https://docs.github.com/en/copilot/reference/custom-instructions-support.
const GH_CLIENTS = ["VS Code", "JetBrains", "github.com", "Copilot CLI", "Visual Studio", "Eclipse", "Xcode"];
const GH_MATRIX: { type: string; cells: string[] }[] = [
  {
    type: "copilot-instructions.md",
    cells: ["Chat og agent", "Chat og agent", "Chat, agent og review", "Ja", "Chat", "Chat og agent", "Chat og agent"],
  },
  {
    type: "*.instructions.md",
    cells: ["Chat og agent", "Chat og agent", "Agent og review", "Ja", "Chat", "Bare agent", "Chat og agent"],
  },
  { type: "AGENTS.md", cells: ["Chat og agent", "Agent", "Agent", "Ja", "Nei", "Bare agent", "Agent"] },
  {
    type: "Agenter (.agent.md)",
    cells: ["Chat og agent", "Chat og agent", "Agent", "/agent", "Nei", "Delvis, agent", "Delvis, agent"],
  },
  { type: "Prompts (.prompt.md)", cells: ["/navn", "/navn", "Nei", "Nei", "/navn", "Nei", "Nei"] },
  { type: "Skills (SKILL.md)", cells: ["Ja", "Forhåndsversjon", "Coding agent", "/skills", "Nei", "Nei", "Nei"] },
  {
    type: "MCP-servere",
    cells: [".vscode/mcp.json", ".idea/mcp.json", "Organisasjonen", "copilot mcp", "Ja", "Nei", "Nei"],
  },
  { type: "Instruksjoner for organisasjonen", cells: ["Nei", "Nei", "Ja", "Nei", "Ja", "Nei", "Nei"] },
  { type: "Personlige instruksjoner", cells: ["Ja", "Ja", "Chat", "Nei", "Ja", "Nei", "Nei"] },
  {
    type: "Copilot Memory",
    cells: ["Bruker, repo og sesjon", "Nei", "Repo", "Repo", "Nei", "Nei", "Nei"],
  },
];

function Mark({ v }: { v: string }) {
  const sym = v === "Ja" ? "✓" : v === "Nei" ? "–" : v === "Ikke aktuelt" ? "i.a." : null;
  if (!sym) return <>{v}</>;
  return (
    <>
      <span aria-hidden="true">{sym}</span>
      <span className="sr-only">{v}</span>
    </>
  );
}

// Kilde: cli/nav-pilot/internal/provider (copilot_launch.go, opencode_launch.go,
// pi_launch.go). settings_table_test.go der sjekker at hver innstilling nav-pilot
// advarer om, står her.
const SETTINGS: { key: string; copilot: string; opencode: string; pi: string }[] = [
  { key: "model", copilot: "Ja", opencode: "Ja", pi: "Ja" },
  { key: "mode", copilot: "Ja", opencode: "Bare plan; autopilot gir advarsel", pi: "Advarsel" },
  { key: "reasoning_effort", copilot: "Ja", opencode: "Bare i opencode run; ellers advarsel", pi: "Advarsel" },
  { key: "context_tier", copilot: "Ja", opencode: "Advarsel", pi: "Advarsel" },
  { key: "allow_all_tools", copilot: "Ja", opencode: "Ja", pi: "Advarsel" },
  { key: "ask_user", copilot: "Ja", opencode: "Advarsel", pi: "Advarsel" },
  { key: "log_level", copilot: "Ja", opencode: "Ja, unntatt none", pi: "Advarsel" },
];

const MCP_WARNING = `⚠ MCP servers turned off for this session (not in Nav's MCP registry, or its URL, command or env differs from the registry entry): <navn>. See https://ki-utvikling.nav.no/verktoy (approved servers); to add one: https://github.com/navikt/copilot/blob/main/apps/mcp-registry/README.md#adding-servers`;

function Section({ children }: { children: ReactNode }) {
  return (
    <section>
      <VStack gap="space-16">{children}</VStack>
    </section>
  );
}

const notes = PARITY.filter((r) => r.note);
const cols = ["Funksjon", "Copilot CLI", "opencode", "pi"];

export default function Klienter() {
  return (
    <DocPage
      label="Referanse"
      title="Klienter"
      description="Hva Copilot CLI, opencode og pi kan når nav-pilot starter dem, og hva som mangler."
      toc={TOC}
      wide
    >
      <Section>
        <LinkableHeading id="velg-klient" size="medium" level="2">
          Velg klient og kjøremiljø
        </LinkableHeading>
        <BodyLong>
          Skal du jobbe i terminalen i Nav, start Copilot CLI eller opencode med {c("nav-pilot")}. nav-pilot setter opp
          og starter klienten. cplt begrenser tilgangen til filer, nettverk og innlogging på maskinen. Manuell sync
          oppdaterer agentpakkefiler, men gir ikke oppsettet og sandkassen du får ved oppstart med nav-pilot.
        </BodyLong>
        <BodyLong>
          I{" "}
          <a href="https://docs.github.com/en/copilot/how-tos/github-copilot-app/agent-sessions" className={linkClass}>
            Copilot-appen
          </a>{" "}
          kjører «This computer» verktøyene på maskinen din. Appen har sin egen lokale sandkasse fra GitHub. I en{" "}
          <a
            href="https://docs.github.com/en/copilot/concepts/security-governance-and-network-settings/about-cloud-sandboxes"
            className={linkClass}
          >
            cloud session
          </a>{" "}
          kjører hele sesjonen hos GitHub, uten tilgang til lokale filer. At verktøyene kjører lokalt, betyr ikke at
          modellen gjør det.
        </BodyLong>
        <ReadMore header="Modeller, språkservere, GitHub og kostnader" size="small">
          <VStack gap="space-8">
            <BodyLong>
              Med{" "}
              <NextLink href="/nav-pilot/lokal" className={linkClass}>
                lokal modell i nav-pilot
              </NextLink>{" "}
              bruker Copilot CLI den lokale modellen for hele sesjonen. I opencode kan en skymodell også delegere
              enkelte oppgaver til en lokal modell. GitHub dokumenterer{" "}
              <a
                href="https://docs.github.com/en/copilot/how-tos/github-copilot-app/add-llm-models"
                className={linkClass}
              >
                lokale modellvalg i Copilot-appen
              </a>{" "}
              som en forhåndsversjon.
            </BodyLong>
            <BodyLong>
              <a href="https://docs.github.com/en/copilot/concepts/customizations/lsp-servers" className={linkClass}>
                Copilot CLI kan bruke språkservere (LSP)
              </a>{" "}
              når de er satt opp.{" "}
              <a href="https://opencode.ai/docs/migrate-v1/" className={linkClass}>
                opencode 2 kjører ikke språkservere
              </a>
              .
            </BodyLong>
            <BodyLong>
              <a href="https://docs.github.com/en/copilot/concepts/copilot-surfaces/copilot-cli" className={linkClass}>
                Copilot CLI
              </a>{" "}
              har GitHub-integrasjon for saker og pull requests. Med nav-pilot kan opencode bruke Copilot-abonnementet
              til modellkall og{" "}
              <NextLink href="/nav-pilot/guider/mcp-gjennom-cplt" className={linkClass}>
                GitHub MCP gjennom cplt
              </NextLink>{" "}
              til å jobbe med GitHub.
            </BodyLong>
            <BodyLong>
              Copilot-modellbruk belastes i AI Credits. Du bruker ingen GitHub AI Credits når du kjører{" "}
              <a
                href="https://docs.github.com/en/copilot/how-tos/github-copilot-app/add-llm-models"
                className={linkClass}
              >
                en lokal modell i Copilot-appen
              </a>
              . Regnekraft og minne i{" "}
              <a
                href="https://docs.github.com/en/billing/concepts/product-billing/cloud-and-local-sandboxes"
                className={linkClass}
              >
                skysandkassen
              </a>{" "}
              går først av kvoten som er inkludert i abonnementet. GitHub fakturerer for bruk utover kvoten. Tilgang til{" "}
              <a
                href="https://docs.github.com/en/copilot/concepts/copilot-surfaces/github-copilot-app"
                className={linkClass}
              >
                appen
              </a>{" "}
              og skysesjoner styres av hver sin GitHub-policy. Se{" "}
              <NextLink href="/retningslinjer" className={linkClass}>
                Navs retningslinjer
              </NextLink>{" "}
              og{" "}
              <NextLink href="/priser" className={linkClass}>
                priser og modeller
              </NextLink>
              .
            </BodyLong>
            <BodyLong>
              Trenger du Docker lokalt, se{" "}
              <NextLink href="/nav-pilot/guider/cplt-gradle#testcontainers" className={linkClass}>
                midlertidig Docker-tilgang gjennom cplt
              </NextLink>
              .
            </BodyLong>
          </VStack>
        </ReadMore>
      </Section>

      <Section>
        <LinkableHeading id="stotte-klienter" size="medium" level="2">
          Klientene
        </LinkableHeading>
        <ScrollRegion label="Tabell: klienter, status og hva du får">
          <Table size="small" className="table-stack" role="table">
            <HeaderRow stack cells={["Klient", "Status", "Hva du får"]} />
            <TableBody role="rowgroup">
              {CLIENTS.map((k) => (
                <TableRow role="row" key={k.name}>
                  <TableDataCell role="cell" className="whitespace-nowrap">
                    {c(k.name)}
                  </TableDataCell>
                  <TableDataCell role="cell" data-label="Status">
                    <Tag size="small" variant={k.tag.variant} className="whitespace-nowrap">
                      {k.tag.text}
                    </Tag>
                  </TableDataCell>
                  <TableDataCell role="cell" data-label="Hva du får">
                    {k.desc}
                  </TableDataCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </ScrollRegion>
        <Bullets>
          <li>
            På en ny maskin spør nav-pilot ikke om klient. Den velger opencode hvis opencode er installert, innlogget og
            i en versjon nav-pilot er testet med, og ellers GitHub Copilot CLI. Har du ingen av dem, spør nav-pilot om
            den skal installere opencode. Har du brukt nav-pilot før, beholder du klienten din.
          </li>
          <li>
            Bytt for én sesjon med {c("--client copilot")}, permanent med {c("nav-pilot config set client copilot")}.
          </li>
          <li>
            I CI og uten terminal starter nav-pilot Copilot CLI når {c("config.toml")} mangler. Bruk{" "}
            {c("--client opencode")} for opencode.
          </li>
          <li>
            Kjører du lokal modell i Copilot CLI og har opencode installert, sier nav-pilot fra én gang at bare opencode
            kan delegere til den lokale modellen. Meldingen følger {c("surveys")}-innstillingen:{" "}
            {c("nav-pilot config set surveys false")} slår den av.
          </li>
        </Bullets>
        <BodyLong>
          Mangler opencode, tilbyr nav-pilot å installere en testet versjon med en av kommandoene under. Sier du nei,
          får du Copilot CLI.
        </BodyLong>
        <VStack gap="space-8" className="[&_pre]:[overflow-wrap:anywhere]">
          <CodeBlock compact>{`# macOS\n${OPENCODE_INSTALL.mac}`}</CodeBlock>
          <CodeBlock compact>{`# Linux og WSL\n${OPENCODE_INSTALL.linux}`}</CodeBlock>
        </VStack>
        <BodyLong>
          På Linux og i WSL anbefaler vi{" "}
          <a href="https://mise.jdx.dev/getting-started.html" className={linkClass}>
            mise
          </a>
          . Installerer du OpenCode med npm, hører det til én Node-versjon og kan forsvinne når Node oppdateres.
        </BodyLong>
      </Section>

      <Section>
        <LinkableHeading id="paritet" size="medium" level="2">
          Hva hver klient kan
        </LinkableHeading>
        <BodyLong>✓ betyr ja, – nei og i.a. ikke aktuelt.</BodyLong>
        <ScrollRegion label="Tabell: hva hver klient kan">
          <Table size="small">
            <HeaderRow cells={cols} />
            <TableBody>
              {PARITY.map((r, i) => (
                <TableRow key={i}>
                  <TableDataCell>
                    <strong>{r.what}</strong>
                    {r.note && (
                      <sup>
                        {" "}
                        <a
                          href={`#merknad-${notes.indexOf(r) + 1}`}
                          aria-label={`merknad ${notes.indexOf(r) + 1}`}
                          className={linkClass}
                        >
                          {notes.indexOf(r) + 1}
                        </a>
                      </sup>
                    )}
                  </TableDataCell>
                  {[r.copilot, r.opencode, r.pi].map((v, j) => (
                    <TableDataCell key={j} className="text-center">
                      <Mark v={v} />
                    </TableDataCell>
                  ))}
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </ScrollRegion>
        <VStack
          as="ol"
          gap="space-4"
          className="list-decimal text-sm"
          style={{ paddingInlineStart: "var(--ax-space-24)" }}
        >
          {notes.map((r, i) => (
            <li key={i} id={`merknad-${i + 1}`}>
              <strong>{r.what}:</strong> {r.note}
            </li>
          ))}
        </VStack>
        <Box background="warning-soft" borderRadius="8" padding="space-16">
          <BodyShort>
            Uten nav-pilots hooks er det verken loop guard (stopper agenten når den gjentar seg) eller maskering. Det
            gjelder alltid pi og opencode uten nav-pilot. Se{" "}
            <a href="#kjente-hull" className={linkClass}>
              Kjente mangler i opencode
            </a>
            .
          </BodyShort>
        </Box>
      </Section>

      <Section>
        <LinkableHeading id="innstillinger" size="medium" level="2">
          Innstillinger per klient
        </LinkableHeading>
        <BodyLong>
          Slik bruker klientene innstillingene i {c("~/.nav-pilot/config.toml")}. ✓ betyr at klienten bruker
          innstillingen. «Advarsel» betyr at klienten mangler en tilsvarende innstilling: nav-pilot sier fra ved
          oppstart og starter uten den.
        </BodyLong>
        <ScrollRegion label="Tabell: innstillinger per klient">
          <Table size="small">
            <HeaderRow cells={["Innstilling", "Copilot CLI", "opencode", "pi"]} />
            <TableBody>
              {SETTINGS.map((r) => (
                <TableRow key={r.key}>
                  <TableHeaderCell scope="row">{c(r.key)}</TableHeaderCell>
                  {[r.copilot, r.opencode, r.pi].map((v, j) => (
                    <TableDataCell key={j}>
                      <Mark v={v} />
                    </TableDataCell>
                  ))}
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </ScrollRegion>
      </Section>

      <Section>
        <LinkableHeading id="mcp-register" size="medium" level="2">
          Navs MCP-register
        </LinkableHeading>
        <BodyLong>
          Nav tillater bare MCP-servere som står i Navs MCP-register (se{" "}
          <NextLink href="/verktoy?type=mcp" className={linkClass}>
            verktøykatalogen
          </NextLink>
          ). Copilot CLI spør GitHub og kjører bare de godkjente. opencode har ingen slik sjekk, så nav-pilot gjør den
          ved oppstart:
        </BodyLong>
        <Bullets>
          <li>
            Servere i opencode-konfigen din som ikke står i registeret, slås av for sesjonen. En ekstern server må ha
            samme URL som i registeret, en lokal må starte en pakke registeret lister.
          </li>
          <li>Kobler du til en avslått server med {c("/mcp")} i sesjonen, avviser hooks-pluginen verktøyene dens.</li>
          <li>Konfigen din endres ikke, og opencode du starter uten nav-pilot, berøres ikke.</li>
          <li>Mangler {c("gh")}, eller svarer ikke GitHub, slår nav-pilot ingenting av. Du får en advarsel.</li>
        </Bullets>
        <BodyLong>
          Ved oppstart ser du hva som ble slått av. {c("nav-pilot doctor")} viser det samme på forhånd.
        </BodyLong>
        {/* The URLs have no break points; let them wrap on a phone. */}
        <div className="[&_pre]:[overflow-wrap:anywhere]">
          <CodeBlock compact>{MCP_WARNING}</CodeBlock>
        </div>
        <BodyLong>
          Slå på en server fra registeret med {c("nav-pilot mcp enable <navn>")}, av med{" "}
          {c("nav-pilot mcp disable <navn>")}. {c("nav-pilot mcp list")} viser hva som hindrer en server, og kommandoen
          som retter det. I cplt spør nav-pilot om sandkassen skal slippe gjennom hostene serverne trenger. Enter betyr
          nei, og {c("nav-pilot config set mcp_hosts off")} slår spørsmålet av. Se{" "}
          <NextLink href="/nav-pilot/guider/feilsoking#mcp" className={linkClass}>
            Når en MCP-server ikke virker
          </NextLink>
          . Hvilke konfigfiler nav-pilot leser, står i{" "}
          <a href={`${HOOKS_DOC}#mcp-servers-outside-navs-registry-1027`} className={linkClass}>
            opencode-hooks.md
          </a>
          .
        </BodyLong>
        <BodyLong>
          Nais MCP trenger innloggingen din. Under cplt kjører cplt serveren på maskinen din, så innloggingen ikke
          kommer inn i sandkassen, likt i Copilot CLI og opencode. I opencode går GitHub-serveren gjennom en proxy i
          cplt som bruker {c("gh")}-innloggingen din. Se{" "}
          <NextLink href="/nav-pilot/guider/mcp-gjennom-cplt" className={linkClass}>
            MCP gjennom cplt
          </NextLink>
          .
        </BodyLong>
        <LinkableHeading id="legg-til-server" size="small" level="3">
          Få en server inn i registeret
        </LinkableHeading>
        <BodyLong>
          Kjører serveren bak fleet-gateway, fyller du ut registerfeltene når du registrerer eller endrer den i{" "}
          <NextLink href="/fleet" className={linkClass}>
            Fleet
          </NextLink>
          . Team copilot gjør en sikkerhetsgjennomgang før de godkjenner oppføringen. Godkjente oppføringer vises i
          MCP-registeret. Se{" "}
          <a href={`${GH}/blob/main/apps/mcp-registry/README.md#adding-servers`} className={linkClass}>
            README for MCP-registeret
          </a>{" "}
          for hvilke felt du skal fylle ut.
        </BodyLong>
      </Section>

      <Section>
        <LinkableHeading id="uten-cplt" size="medium" level="2">
          Uten cplt
        </LinkableHeading>
        <BodyLong>
          cplt er sandkassen som holder agenten unna SSH-nøkler, skytilganger og andre hemmeligheter (se{" "}
          <NextLink href="/nav-pilot/forklaring/sandkassen" className={linkClass}>
            Sandkassen
          </NextLink>
          ). Uten cplt starter ingen klient. {c("--no-sandbox")} finnes ikke lenger. nav-pilot avslutter med en
          feilmelding som viser hvordan du installerer cplt.
        </BodyLong>
      </Section>

      <Section>
        <LinkableHeading id="opencode" size="medium" level="2">
          opencode
        </LinkableHeading>
        <Bullets>
          <li>
            nav-pilot legger AGENTS.md, skills, kommandoer og agenter i {c("~/.config/opencode/")} og oppdaterer dem ved
            hver oppstart. Filer du har endret selv, lar den være.
          </li>
          <li>
            Oppstarten venter ikke på GitHub. nav-pilot bruker kopien av agentpakka i {c("~/.nav-pilot/sources/")} og
            henter ny i bakgrunnen, høyst én gang i timen. Bare første oppstart venter på nedlastingen.
          </li>
          <li>
            Velger du ikke modell selv, bruker nav-pilot standarden agentpakka oppgir. For agentpakka nav-pilot er det
            GPT-6.2 Sol.
          </li>
          <li>
            {c("nav-pilot export opencode")} skriver agentpakka til {c(".opencode/")} i repoet. Du trenger det ikke for
            å bruke opencode.
          </li>
          <li>nav-pilot setter opp OpenTelemetry for opencode når telemetri er på i nav-pilot.</li>
        </Bullets>
        <LinkableHeading id="testet-versjon" size="small" level="3">
          Testet versjon
        </LinkableHeading>
        <BodyLong>
          nav-pilot er testet mot opencode {c(OPENCODE2_RANGE)}. Utenfor dette advarer nav-pilot og starter likevel, men
          hooks og delegeringssperre er ikke testet. {c("nav-pilot doctor")} viser versjonen din. opencode 1 er ikke
          lenger støttet og starter ikke. Da viser nav-pilot kommandoen som oppgraderer til opencode 2. opencode 3
          starter ikke før vi har testet den.
        </BodyLong>
        <BodyLong>opencode 2 krever:</BodyLong>
        <Bullets>
          <li>
            macOS eller Linux med cplt fra 22. oktober 2026 eller nyere ({c("cplt --version")} minst{" "}
            {c("2026.10.22-172931")}). Med eldre cplt stopper nav-pilot og sier hvordan du oppdaterer.
          </li>
          <li>På Linux må bubblewrap ({c("bwrap")}) være installert.</li>
          <li>
            Med Linux-kjerne eldre enn 6.7 kan ikke cplt stenge portene til sesjonen. Da beskytter bare passordet til
            tjenesten den.
          </li>
        </Bullets>
        <LinkableHeading id="opencode-1" size="small" level="3">
          Fra opencode 1 til 2
        </LinkableHeading>
        <BodyLong>
          nav-pilot sluttet å støtte OpenCode 1 den 3. desember 2026. Oppdateringen OpenCode 1 selv tilbyr, holder deg
          på versjon 1. Bruk kommandoen som passer for måten du installerte OpenCode på:
        </BodyLong>
        <Bullets>
          <li>Homebrew: {c("brew uninstall opencode && brew install anomalyco/tap/opencode-v2")}</li>
          <li>npm: {c("npm uninstall -g opencode-ai && npm i -g @opencode/cli@2.1.4")}</li>
          <li>Installasjonsskriptet: {c("rm ~/.opencode/bin/opencode && npm i -g @opencode/cli@2.1.4")}</li>
          <li>
            Har du mise på Linux, bytter du ut {c("npm i -g @opencode/cli@2.1.4")} over med {c(OPENCODE_INSTALL.linux)}
          </li>
        </Bullets>
        <BodyLong>
          Oppgraderingen kan ikke angres: opencode 2 skriver om databasen fra opencode 1. Du må logge inn på nytt, fordi
          innloggingen ({c("auth.json")}) ikke blir med. Når du starter opencode 1, viser nav-pilot den riktige
          kommandoen for din maskin.
        </BodyLong>
        <LinkableHeading id="deling-og-oppdatering" size="small" level="3">
          Deling og oppdatering
        </LinkableHeading>
        <BodyLong>
          Hver sesjon nav-pilot starter, får {c('"share": "disabled"')} og {c('"autoupdate": "notify"')}, uansett hva{" "}
          {c("opencode.json")} sier. Deling ville lastet opp sesjonen til opencode.ai, og en oppdatering midt i en
          sesjon kunne gitt deg en versjon utenfor det testede området. nav-pilot setter også {c('"share": "disabled"')}{" "}
          i {c("~/.config/opencode/opencode.json")} når fila ikke sier noe om deling. Står det {c('"auto"')} der, får du
          en advarsel.
        </BodyLong>
        <BodyLong>
          Sesjoner nav-pilot starter, får lese filene i {c("~/.config/opencode/")} uten å spørre om{" "}
          {c("external_directory")}, men ikke endre dem. Har du satt {c("external_directory")} til {c('"deny"')}, legger
          nav-pilot ikke til noe. Detaljene står i{" "}
          <a href={`${HOOKS_DOC}#what-else-a-launch-sets`} className={linkClass}>
            opencode-hooks.md
          </a>
          .
        </BodyLong>
        <LinkableHeading id="delegering" size="small" level="3">
          Lokal delegering
        </LinkableHeading>
        <BodyLong>
          Bare i opencode kan hovedagenten kjøre i skyen og delegere avgrensede jobber til {c("local-worker")}, en
          subagent på den lokale modellen. {c("local_dispatch")} styrer hvor mye som delegeres. Se{" "}
          <NextLink href="/nav-pilot/guider/lokal#delegering" className={linkClass}>
            Styr delegeringen
          </NextLink>
          .
        </BodyLong>
      </Section>

      <Section>
        <LinkableHeading id="copilot-cli" size="medium" level="2">
          Copilot CLI
        </LinkableHeading>
        <BodyLong>
          {c("mode = autopilot")}, {c("context_tier")}, {c("ask_user")} og utvidelser (extensions) finnes bare i Copilot
          CLI. I cplt kjører Copilot CLI kommandoer på egen hånd og spør når den trenger det, med mindre du har satt{" "}
          {c("nav-pilot config set autonomy conservative")}. En lokal modell tar hele sesjonen, uten delegering, se{" "}
          <NextLink href="/nav-pilot/lokal" className={linkClass}>
            Lokal modell på Mac
          </NextLink>
          .
        </BodyLong>
        <Box background="info-soft" borderRadius="8" padding="space-16">
          <BodyShort size="small">
            nav-pilot henter ikke GitHub-tokenet selv. Copilot prioriterer {c("COPILOT_GITHUB_TOKEN")}, {c("GH_TOKEN")},
            så {c("GITHUB_TOKEN")}. På macOS sender cplt {c("gh auth token --hostname github.com")} som {c("GH_TOKEN")}{" "}
            og stenger Keychain når Copilot og gh bruker samme konto, og lar Keychain være åpen når kontoene er ulike
            eller tvetydige. {c("copilot_auth_mode")} filtrerer bare miljøet før cplt starter. {c("env_only")} krever
            token der, og {c("gh_only")} fjerner variablene.
          </BodyShort>
        </Box>
      </Section>

      <Section>
        <LinkableHeading id="pi" size="medium" level="2">
          pi{" "}
          <Tag variant="warning" size="small">
            eksperimentell
          </Tag>
        </LinkableHeading>
        <BodyLong>
          Installer pi med {c("npm i -g @earendil-works/pi-coding-agent")}. nav-pilot legger agentpakka i{" "}
          {c("~/.nav-pilot/pi/")} og gir pi skills og AGENTS.md som flagg. Dette mangler:
        </BodyLong>
        <Bullets>
          <li>Hooks: ingen maskering, ingen loop guard og ingen gates.</li>
          <li>
            {c("--agent")}: pi kan ikke bytte agent. Personaen blir en del av systemprompten, og {c("tools:")} gjelder
            ikke.
          </li>
          <li>
            Lokal modell: ingen {c("local-worker")}, {c("local_dispatch")} eller {c("local_endpoint")}.
          </li>
          <li>Sjekk mot Navs MCP-register.</li>
          <li>
            Innstillingene {c("mode")}, {c("reasoning_effort")}, {c("context_tier")}, {c("allow_all_tools")},{" "}
            {c("ask_user")} og {c("log_level")}. nav-pilot advarer om dem.
          </li>
        </Bullets>
      </Section>

      <Section>
        <LinkableHeading id="kjente-hull" size="medium" level="2">
          Kjente mangler i opencode
        </LinkableHeading>
        <BodyLong>Hookene kjører som en plugin nav-pilot legger inn ved oppstart. Dette dekker de ikke:</BodyLong>
        <Bullets>
          <li>Vedlegg som bilder og PDF-er går til modellen uten maskering. Maskeringen virker på tekst.</li>
          <li>
            Sjekken mot MCP-registeret dekker ikke servere du legger til midt i sesjonen, konfig fra{" "}
            {c(".well-known/opencode")} eller en organisasjon du er logget inn i, eller administrerte innstillinger på
            macOS.
          </li>
          <li>
            Plugins i repoet ({c(".opencode/plugin")} og {c("plugin")} i repoets {c("opencode.json")}) er kode som
            kjører med agentens rettigheter, i sandkassen. I opencode 2 kan en slik plugin også slå av nav-pilots hooks.
            Stoler du ikke på repoet, start med {c("OPENCODE_DISABLE_PROJECT_CONFIG=1")}. Da laster opencode verken
            plugins, MCP-servere eller konfig fra repoet.
          </li>
          <li>
            Hovedagenten kan velge en annen modell for en underagent, og valget går foran modellen i agentpakka.
            opencode spør deg ikke (
            <a href="https://github.com/anomalyco/opencode/issues/51071" className={linkClass}>
              opencode#51071
            </a>
            ). Så lenge lista over tillatte leverandører som nav-pilot setter ved oppstart gjelder, må modellen være en
            GitHub Copilot-modell eller den lokale modellen. Utvidelser og konfig som endres senere, er ikke dekket.
            Valget kan gi en dyrere modell og høyere forbruk av AI Credits. Betyr kostnaden noe, sjekk hvilken modell
            underagenten kjører på, og skriv i oppdraget at modellen ikke skal byttes. Lager du agentpakker: modellen du
            setter i agentfila, er et råd, ikke en garanti.
          </li>
          <li>
            <strong>Tale (GPT-Live) er ikke tillatt med nav-pilot.</strong> Talefunksjonen i opencode 2.1 kobler seg
            rett til OpenAI, xAI eller Google når den finner en API-nøkkel for dem, lagret i opencode eller i en
            miljøvariabel som {c("OPENAI_API_KEY")}. Den sjekker ikke lista over tillatte leverandører, så nav-pilots
            sperre stopper den ikke. Ikke lagre nøkler for openai, xai eller google i opencode, og ikke bruk tale. cplt
            slipper ikke miljøvariabler med slike nøkler inn i sandkassen som standard. Med cplt 2026.10.23-070444 eller
            nyere stenger nav-pilot dem også når noen slipper dem inn med {c("--pass-env")}, {c("--inherit-env")} eller{" "}
            {c(".cplt.toml")} (
            <a href="https://github.com/navikt/cplt/pull/817" className={linkClass}>
              navikt/cplt#817
            </a>
            ). Lagrede nøkler og tale via OpenCode Console kan likevel ikke stenges med konfig.
          </li>
        </Bullets>
        <BodyShort size="small" textColor="subtle">
          Resten, blant annet kodemodus og hva terminalen viser, står i{" "}
          <a href={HOOKS_DOC} className={linkClass}>
            opencode-hooks.md
          </a>
          .
        </BodyShort>
      </Section>
      <Section>
        <LinkableHeading id="github-klienter" size="medium" level="2">
          GitHubs egne klienter
        </LinkableHeading>
        <BodyLong>
          Agentpakka er vanlige filer, så den virker også uten nav-pilot. Tabellen viser hvilke artefakttyper GitHubs
          klienter leser. «Agent» betyr Copilot coding agent, «chat» betyr Copilot Chat.
        </BodyLong>
        <div className="relative overflow-x-auto" role="region" tabIndex={0} aria-labelledby="github-klienter-tabell">
          <Table size="small">
            <caption id="github-klienter-tabell" className="sr-only">
              Artefakttyper og hvilke av GitHubs klienter som leser dem
            </caption>
            <HeaderRow cells={["Type", ...GH_CLIENTS]} />
            <TableBody>
              {GH_MATRIX.map((r) => (
                <TableRow key={r.type}>
                  <TableHeaderCell scope="row" className="whitespace-nowrap">
                    {r.type}
                  </TableHeaderCell>
                  {r.cells.map((v, j) => (
                    <TableDataCell key={j} className="whitespace-nowrap">
                      <Mark v={v} />
                    </TableDataCell>
                  ))}
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
        <LinkableHeading id="installere-i-github-klienter" size="small" level="3">
          Slik installerer du
        </LinkableHeading>
        <Bullets>
          <li>
            Agenter, instruksjoner og prompts er enkeltfiler. Kopier fila til {c(".github/agents/")},{" "}
            {c(".github/instructions/")} eller {c(".github/prompts/")} i repoet.
          </li>
          <li>
            En skill er en mappe med {c("SKILL.md")} og eventuelle støttefiler, for eksempel {c("references/")}. Kopier
            hele mappa til {c(".github/skills/<navn>/")}. Coding agent ser bare filer som ligger i repoet.
          </li>
          <li>
            Personlige skills som gjelder i alle repoer, legger du i {c("~/.copilot/skills/")} (VS Code og Copilot CLI).
            I JetBrains må skills slås på under Settings &gt; GitHub Copilot &gt; Chat &gt; Agent.
          </li>
          <li>
            MCP-servere: {c(".vscode/mcp.json")} eller {c(".idea/mcp.json")} i repoet, {c("copilot mcp add")} i Copilot
            CLI. Copilot CLI sjekker ikke innebygde servere mot enterprise-lista over tillatte MCP-servere, og en server
            du kobler til, overstyrer ikke {c("tools")}-lista i en agent.
          </li>
        </Bullets>
        <BodyShort size="small" textColor="subtle">
          Kilde:{" "}
          <a href="https://docs.github.com/en/copilot/reference/custom-instructions-support" className={linkClass}>
            GitHubs støttetabell for tilpasninger
          </a>
          , sist sjekket 30. juni 2026.
        </BodyShort>
      </Section>
    </DocPage>
  );
}
