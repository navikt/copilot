import type { Metadata } from "next";
import { Box, VStack, Heading, BodyShort, BodyLong, HGrid, Link } from "@navikt/ds-react";
import { PageHero } from "@/components/page-hero";
import {
  PersonGroupIcon,
  LaptopIcon,
  CheckmarkCircleIcon,
  XMarkOctagonIcon,
  ShieldLockIcon,
  ClockIcon,
} from "@navikt/aksel-icons";
import NextLink from "next/link";
import { ScrollRegion } from "@/components/scroll-region";

export const metadata: Metadata = {
  title: "Retningslinjer",
  description: "Regler og rammer for bruk av GitHub Copilot og KI-verktøy i Nav.",
};

export default function RetningslinjerPage() {
  return (
    <main id="hovedinnhold" tabIndex={-1}>
      <PageHero title="Retningslinjer" description="Regler og rammer for bruk av GitHub Copilot og KI-verktøy i Nav." />
      <div className="max-w-7xl mx-auto">
        <Box
          paddingBlock={{ xs: "space-16", sm: "space-20", md: "space-24" }}
          paddingInline={{ xs: "space-16", sm: "space-20", md: "space-32", lg: "space-40" }}
        >
          <VStack gap={{ xs: "space-24", md: "space-32" }}>
            {/* Quick start callout */}
            <Box background="info-soft" padding="space-16" borderRadius="8">
              <BodyShort>
                <strong>Ny bruker?</strong> Start med{" "}
                <NextLink href="/kom-i-gang" className="text-blue-600 hover:underline">
                  Kom i gang
                </NextLink>{" "}
                for en trinnvis guide til å sette opp Copilot.
              </BodyShort>
            </Box>

            {/* Hvem kan bruke det */}
            <Section icon={<PersonGroupIcon aria-hidden />} title="Hvem kan bruke GitHub Copilot?">
              <VStack gap="space-8">
                <BodyLong>
                  GitHub Copilot Business er tilgjengelig for alle ansatte i Utvikling og Data, så lenge vi har lisenser
                  tilgjengelig. Konsulenter kan også få tilgang. Se egen seksjon under.
                </BodyLong>
                <BodyLong>
                  Du kan sjekke din tilgang på{" "}
                  <Link href="https://github.com/settings/copilot" target="_blank" rel="noopener noreferrer">
                    GitHub Copilot-innstillinger
                  </Link>
                  . Det skal stå &laquo;Copilot Business&raquo; og at lisensen kommer fra navikt-organisasjonen.
                </BodyLong>
              </VStack>
            </Section>

            {/* Hvor kan det brukes */}
            <Section icon={<LaptopIcon aria-hidden />} title="Hvor kan Copilot brukes?">
              <BodyLong>
                Du kan bruke Copilot i alle GitHub-prosjekter som ikke inneholder personopplysninger eller
                skjermingsverdig informasjon. Kildekode inneholder normalt ikke personopplysninger. Personvern avklares
                i egne prosesser, uavhengig av Copilot.
              </BodyLong>
            </Section>

            {/* Hva er tillatt */}
            <Section icon={<CheckmarkCircleIcon aria-hidden className="text-green-600" />} title="Hva er tillatt?">
              <VStack gap="space-12">
                <HGrid columns={{ xs: 1, md: 2 }} gap="space-12">
                  <AllowedItem title="GitHub Copilot Business">
                    Kodeforslag, Chat og Agent mode i editoren, Copilot CLI i terminalen og Copilot cloud agent på
                    GitHub.
                  </AllowedItem>
                  <AllowedItem title="Alle modeller i Copilot">
                    Du kan bruke alle modeller som er tilgjengelige gjennom GitHub Copilot, inkludert de fra Anthropic,
                    Google og OpenAI, så lenge Nav ikke har slått dem av. Bruk &laquo;Auto&raquo; for å la Copilot velge
                    modell. Se{" "}
                    <NextLink href="/priser" className="text-blue-600 hover:underline">
                      priser og modeller
                    </NextLink>
                    .
                  </AllowedItem>
                  <AllowedItem title="KI-agenter">
                    <ul className="list-disc" style={{ paddingInlineStart: "var(--ax-space-20)" }}>
                      <li>
                        Terminal: start agenter med <code>nav-pilot</code> (cplt).
                      </li>
                      <li>VS Code og IntelliJ: greit. Slå på editorens sandkasse hvis den har en.</li>
                      <li>Aldri bruk Allow all, Autopilot eller global auto-godkjenning.</li>
                    </ul>
                    <NextLink
                      href="/nav-pilot/forklaring/sandkassen#ide-klienter"
                      className="text-blue-600 hover:underline"
                    >
                      Slik gjør du det
                    </NextLink>
                  </AllowedItem>
                  <AllowedItem title="Copilot CLI, opencode og pi i terminalen">
                    Copilot CLI, opencode og pi, installert med{" "}
                    <NextLink href="/nav-pilot" className="text-blue-600 hover:underline">
                      nav-pilot
                    </NextLink>
                    , er tillatt når agenten kjører i{" "}
                    <NextLink href="/cplt" className="text-blue-600 hover:underline">
                      cplt
                    </NextLink>
                    . Copilot CLI og opencode bruker Copilot-abonnementet, mens pi er tillatt inntil videre.
                  </AllowedItem>
                  <AllowedItem title="Nav-godkjente MCP-servere">
                    MCP-servere fra{" "}
                    <NextLink href="/verktoy" className="text-blue-600 hover:underline">
                      Verktøy-katalogen
                    </NextLink>{" "}
                    er godkjent for bruk. De utvider Copilot med Nav-spesifikke verktøy.
                  </AllowedItem>
                  <AllowedItem title="Copilot cloud agent">
                    Cloud agent kan brukes til avgrensede oppgaver (bugfiks, tester, dokumentasjon). Agenten lager en PR
                    som må gjennomgås og godkjennes av et menneske før merge.
                  </AllowedItem>
                  <AllowedItem title="Custom instructions og agenter">
                    Team kan lage egne instruksjoner, agenter og skills i sine repoer. Org-nivå agenter publiseres av
                    plattformteamet.
                  </AllowedItem>
                </HGrid>
              </VStack>
            </Section>

            {/* Hva er IKKE tillatt */}
            <Section icon={<XMarkOctagonIcon aria-hidden className="text-red-600" />} title="Hva er IKKE tillatt?">
              <VStack gap="space-12">
                <HGrid columns={{ xs: 1, md: 2 }} gap="space-12">
                  <ForbiddenItem title="Private Copilot-abonnement">
                    Copilot Individual eller andre personlige abonnement skal ikke brukes til Nav-arbeid. Det er uklart
                    hvilke data som samles inn i disse versjonene.
                  </ForbiddenItem>
                  <ForbiddenItem title="Verktøy med eget abonnement eller egen API-nøkkel">
                    KI-verktøy som bruker et eget abonnement eller en egen API-nøkkel utenfor Copilot, er ikke tillatt.
                    Du kan bruke Claude- og GPT-modellene via Copilot.
                  </ForbiddenItem>
                  <ForbiddenItem title="Privat bruk på Nav-lisens">
                    Nav-lisensen er kun for Nav-relatert arbeid. Unntaket er opplæring på fagtorsdag og lignende.
                  </ForbiddenItem>
                  <ForbiddenItem title="Tredjeparters MCP-servere uten godkjenning">
                    MCP-servere utenfor Nav-katalogen kan sende kode og kontekst til eksterne tjenester. Bruk kun
                    godkjente servere fra Verktøy-siden.
                  </ForbiddenItem>
                  <ForbiddenItem title="Agenter uten isolasjon">
                    Å kjøre KI-agenter med ubegrenset tilgang til Nav-utstyr er ikke tillatt. Bruk cplt eller
                    tilsvarende isolasjon, også for personlig agentarbeid på utstyret. Aldri bruk Allow all, Autopilot
                    eller global auto-godkjenning.
                  </ForbiddenItem>
                </HGrid>
              </VStack>
            </Section>

            {/* Sandboxing / isolasjon */}
            <Section icon={<ShieldLockIcon aria-hidden />} title="Krav: agenter skal kjøre isolert">
              <VStack gap="space-8">
                <BodyLong>
                  Når du bruker en KI-agent på Nav-utstyr, skal agenten kjøre i en sandkasse eller tilsvarende
                  isolasjon. Kravet gjelder all agentbruk på utstyret, både Nav-relatert arbeid og personlig
                  agentarbeid.
                </BodyLong>
                <BodyLong>
                  Bruk{" "}
                  <NextLink href="/cplt" className="text-blue-600 hover:underline">
                    cplt
                  </NextLink>
                  , Navs egen sandkasse for KI-agenter. Velger du en annen løsning, må du selv sette deg inn i og
                  aktivere isolasjonen agentklienten tilbyr, eller bruke en annen mekanisme (for eksempel VM eller
                  container). Ikke kjør agenter med ubegrenset tilgang til maskinen.
                </BodyLong>
                <ul className="list-disc" style={{ paddingInlineStart: "var(--ax-space-20)" }}>
                  <li>
                    Terminal: start agenter med <code>nav-pilot</code> (cplt).
                  </li>
                  <li>VS Code og IntelliJ: greit. Slå på editorens sandkasse hvis den har en.</li>
                  <li>Aldri bruk Allow all, Autopilot eller global auto-godkjenning.</li>
                </ul>
                <BodyLong>
                  <NextLink
                    href="/nyheter/sandboxing-er-pakrevd-pa-nav-utstyr"
                    className="text-blue-600 hover:underline"
                  >
                    Les mer om kravet
                  </NextLink>
                  .
                </BodyLong>
              </VStack>
            </Section>

            {/* Personvern */}
            <Section icon={<ShieldLockIcon aria-hidden />} title="Personvern og datainnsamling">
              <VStack gap="space-8">
                <BodyLong>
                  GitHub Copilot Business samler bruksdata, for eksempel om du godtar eller avviser forslag, hvor lenge
                  du venter, og hvilke funksjoner du bruker. Dataene kan knyttes til pseudonyme IDer.
                </BodyLong>
                <BodyLong>
                  Nav henter rapporter fra GitHub om hver brukers Copilot-bruk og kostnad, knyttet til
                  GitHub-brukernavnet. Se{" "}
                  <NextLink href="/personvern" className="text-blue-600 hover:underline">
                    personvernsiden
                  </NextLink>
                  .
                </BodyLong>
                <BodyLong>
                  Copilot Business beholder ikke prompter eller forslag (suggestions) etter at de er levert. Koden din
                  brukes ikke til å trene modeller.
                </BodyLong>
                <BodyLong>
                  Les mer i{" "}
                  <Link
                    href="https://docs.github.com/en/site-policy/privacy-policies/github-copilot-for-business-privacy-statement"
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    GitHub Copilot Privacy Statement
                  </Link>
                  .
                </BodyLong>
              </VStack>
            </Section>

            {/* Ditt ansvar */}
            <Section icon={<PersonGroupIcon aria-hidden />} title="Ditt ansvar som utvikler">
              <VStack gap="space-8">
                <BodyLong>
                  Copilot er et verktøy. Du er ansvarlig for koden som går i produksjon. De samme kravene gjelder
                  uansett om koden er skrevet av deg, generert av KI, eller hentet fra andre kilder:
                </BodyLong>
                <ol className="list-decimal list-inside space-y-2">
                  <li>
                    <BodyShort as="span">Vurder alltid forslagene kritisk og bruk sunn fornuft</BodyShort>
                  </li>
                  <li>
                    <BodyShort as="span">Skriv tester for å verifisere at koden fungerer som forventet</BodyShort>
                  </li>
                  <li>
                    <BodyShort as="span">Bruk code review. Copilot erstatter ikke en annen utviklers blikk</BodyShort>
                  </li>
                  <li>
                    <BodyShort as="span">
                      Bruk sikkerhetsverktøy som GitHub Code Scanning for kjente sårbarheter
                    </BodyShort>
                  </li>
                </ol>
                <BodyLong>
                  Se også{" "}
                  <NextLink href="/praksis" className="text-blue-600 hover:underline">
                    God praksis
                  </NextLink>{" "}
                  for konkrete tips om hvordan du jobber effektivt og trygt med Copilot.
                </BodyLong>
              </VStack>
            </Section>

            {/* Bevisst KI-bruk */}
            <Section icon={<LaptopIcon aria-hidden />} title="Bevisst KI-bruk">
              <VStack gap="space-8">
                <BodyLong>
                  Forskning viser at utviklere som bruker KI bevisst lærer mer enn de som delegerer blindt. Nav
                  oppfordrer til &laquo;generer-så-forstå&raquo;-mønsteret: la KI generere, men still spørsmål om
                  hvorfor, verifiser at du forstår, og tilpass aktivt.
                </BodyLong>
                <BodyLong>
                  Still deg to spørsmål før du gir agenten en oppgave. Det første er om du skal lære dette. I &laquo;rød
                  sone&raquo; (feilsøking, nye konsepter, kjernelogikk og arkitekturbeslutninger) skriver du koden selv
                  først og bruker KI som støtte, ikke omvendt. I &laquo;grønn sone&raquo; (boilerplate, teknologi du kan
                  fra før, konfigurasjon, refaktorering med kjent mål og testdata) kan agenten skrive koden.
                </BodyLong>
                <BodyLong>
                  Det andre er hva som skjer hvis agenten tar feil. Vurder risikoen som lav, middels eller høy. Høy
                  risiko gjelder sikkerhetskritisk kode (autentisering, tilgangsstyring, validering av input, signering,
                  kryptering og nøkler) og alt som berører nettverk, hemmeligheter, MCP-servere, produksjon eller
                  persondata. Det gjelder også konfigurasjon, infrastruktur, CI/CD, rettigheter og migreringer. Agenten
                  behandler middels risiko som høy. Ved høy risiko kan agenten skrive koden, men i små steg. Er det
                  samtidig noe du skal lære (rød sone), får du stubber og skriver koden selv. Du leser hver endring, og
                  en kollega ser over før merge, også når du lager PR-en selv.
                </BodyLong>
                <BodyLong>
                  Jo mer agenten jobber på egen hånd, jo strengere rammer trenger den. Lokalt kjører den i cplt med
                  sandbox og git guard. I skyen jobber den på én branch per oppgave, og et menneske merger alltid. Ingen
                  persondata eller hemmeligheter i prompter eller kontekst.
                </BodyLong>
              </VStack>
            </Section>

            {/* Konsulenter */}
            <Section icon={<PersonGroupIcon aria-hidden />} title="Konsulenter">
              <VStack gap="space-8">
                <BodyLong>
                  Konsulenter kan få lisens gjennom Nav, eller bruke Copilot Business-lisenser fra egen arbeidsgiver.
                  Samme regler gjelder som for ansatte.
                </BodyLong>
                <BodyLong>
                  Det er ikke tillatt å bruke Copilot Individual (selv om det er kjøpt av arbeidsgiver) til Nav-arbeid.
                </BodyLong>
              </VStack>
            </Section>

            {/* Endringslogg */}
            <Section icon={<ClockIcon aria-hidden />} title="Endringslogg">
              <ScrollRegion label="Tabell: endringslogg">
                <table className="text-sm w-full">
                  <thead>
                    <tr className="border-b">
                      <th
                        className="text-left font-medium"
                        style={{ paddingBlock: "var(--ax-space-8)", paddingRight: "var(--ax-space-16)" }}
                      >
                        Dato
                      </th>
                      <th className="text-left font-medium" style={{ paddingBlock: "var(--ax-space-8)" }}>
                        Endring
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    <tr className="border-b">
                      <td
                        className="whitespace-nowrap align-top"
                        style={{ paddingBlock: "var(--ax-space-8)", paddingRight: "var(--ax-space-16)" }}
                      >
                        2026-11-25
                      </td>
                      <td style={{ paddingBlock: "var(--ax-space-8)" }}>
                        Copilot i VS Code og IntelliJ er greit med editorens sandkasse på. Aldri Allow all, Autopilot
                        eller global auto-godkjenning.
                      </td>
                    </tr>
                    <tr className="border-b">
                      <td
                        className="whitespace-nowrap align-top"
                        style={{ paddingBlock: "var(--ax-space-8)", paddingRight: "var(--ax-space-16)" }}
                      >
                        2026-10-11
                      </td>
                      <td style={{ paddingBlock: "var(--ax-space-8)" }}>
                        pi via nav-pilot er tillatt i cplt inntil videre.
                      </td>
                    </tr>
                    <tr className="border-b">
                      <td
                        className="whitespace-nowrap align-top"
                        style={{ paddingBlock: "var(--ax-space-8)", paddingRight: "var(--ax-space-16)" }}
                      >
                        2026-10-10
                      </td>
                      <td style={{ paddingBlock: "var(--ax-space-8)" }}>
                        Copilot CLI og opencode via nav-pilot er tillatt i cplt. Fjernet Copilot Workspace, som er
                        avviklet. Lagt til krav om <code>chat.agent.sandbox.enabled</code> i VS Code. Bevisst KI-bruk
                        har fått en risikoakse i tillegg til grønn og rød sone.
                      </td>
                    </tr>
                    <tr className="border-b">
                      <td
                        className="whitespace-nowrap align-top"
                        style={{ paddingBlock: "var(--ax-space-8)", paddingRight: "var(--ax-space-16)" }}
                      >
                        2026-08-13
                      </td>
                      <td style={{ paddingBlock: "var(--ax-space-8)" }}>
                        Lagt til krav om at KI-agenter skal kjøre isolert (sandbox) på Nav-utstyr, med cplt som anbefalt
                        løsning. Gjelder også personlig agentarbeid.
                      </td>
                    </tr>
                    <tr className="border-b">
                      <td
                        className="whitespace-nowrap align-top"
                        style={{ paddingBlock: "var(--ax-space-8)", paddingRight: "var(--ax-space-16)" }}
                      >
                        2026-05-05
                      </td>
                      <td style={{ paddingBlock: "var(--ax-space-8)" }}>
                        Lagt til retningslinjer for agent mode, coding agent, MCP-servere og BYOK. Fjernet krav om
                        &laquo;block public code matching&raquo;. Ny seksjon om bevisst KI-bruk.
                      </td>
                    </tr>
                    <tr className="border-b">
                      <td
                        className="whitespace-nowrap align-top"
                        style={{ paddingBlock: "var(--ax-space-8)", paddingRight: "var(--ax-space-16)" }}
                      >
                        2025-09-02
                      </td>
                      <td style={{ paddingBlock: "var(--ax-space-8)" }}>Copilot tilgjengelig for konsulenter</td>
                    </tr>
                    <tr className="border-b">
                      <td
                        className="whitespace-nowrap align-top"
                        style={{ paddingBlock: "var(--ax-space-8)", paddingRight: "var(--ax-space-16)" }}
                      >
                        2024-05-29
                      </td>
                      <td style={{ paddingBlock: "var(--ax-space-8)" }}>Copilot for konsulenter lagt til</td>
                    </tr>
                    <tr>
                      <td
                        className="whitespace-nowrap align-top"
                        style={{ paddingBlock: "var(--ax-space-8)", paddingRight: "var(--ax-space-16)" }}
                      >
                        2023-09-05
                      </td>
                      <td style={{ paddingBlock: "var(--ax-space-8)" }}>Første versjon</td>
                    </tr>
                  </tbody>
                </table>
              </ScrollRegion>
            </Section>

            {/* Spørsmål */}
            <Box background="neutral-soft" padding="space-16" borderRadius="8">
              <VStack gap="space-8">
                <Heading size="small" level="2">
                  Har du spørsmål?
                </Heading>
                <BodyLong>
                  Ta kontakt i{" "}
                  <Link href="https://nav-it.slack.com/archives/C0ASJSZK8P8" target="_blank" rel="noopener noreferrer">
                    #ki-produktutvikling-diskusjon
                  </Link>{" "}
                  på Slack.
                </BodyLong>
              </VStack>
            </Box>
          </VStack>
        </Box>
      </div>
    </main>
  );
}

function Section({ icon, title, children }: { icon: React.ReactNode; title: string; children: React.ReactNode }) {
  return (
    <VStack gap="space-12">
      <div className="flex items-center gap-3">
        <span className="text-xl">{icon}</span>
        <Heading size="small" level="2">
          {title}
        </Heading>
      </div>
      {children}
    </VStack>
  );
}

function AllowedItem({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <Box background="success-soft" padding="space-12" borderRadius="8">
      <VStack gap="space-4">
        <Heading size="xsmall" level="3">
          {title}
        </Heading>
        <BodyShort as="div" size="small">
          {children}
        </BodyShort>
      </VStack>
    </Box>
  );
}

function ForbiddenItem({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <Box background="danger-soft" padding="space-12" borderRadius="8">
      <VStack gap="space-4">
        <Heading size="xsmall" level="3">
          {title}
        </Heading>
        <BodyShort size="small">{children}</BodyShort>
      </VStack>
    </Box>
  );
}
