import { BodyLong, Box, Label, Tag, VStack } from "@navikt/ds-react";
import type { Metadata } from "next";
import NextLink from "next/link";
import { CodeBlock } from "@/components/code-block";
import { LinkableHeading } from "@/components/linkable-heading";
import { Bullets, DocPage, code, linkClass } from "@/components/nav-pilot/doc-page";
import type { TocItem } from "@/components/table-of-contents";
import { NAV_PILOT_BREW_INSTALL, NAV_PILOT_BREW_UPGRADE } from "@/lib/install-commands";
import { getLocalModels } from "@/lib/local-models";

// "AI" stays in the AI credit wording: AI credits is GitHub's name for the billing unit. Other Norwegian text says KI.

export const metadata: Metadata = {
  title: "Kom i gang med lokal modell på Mac",
  description:
    "Installer nav-pilot, last ned en kodemodell og bruk opencode til å delegere en oppgave til modellen på Macen din.",
};

const TOC: TocItem[] = [
  { id: "sjekk-maskinen", label: "1. Sjekk maskinen" },
  { id: "installer", label: "2. Installer" },
  { id: "sett-opp-modellen", label: "3. Sett opp modellen" },
  { id: "forste-okt", label: "4. Første sesjon" },
  { id: "forste-decide", label: "5. Første decide" },
  { id: "videre", label: "6. Veien videre" },
  { id: "gode-til", label: "Hva lokale modeller er gode til" },
];

const CHECK_MACHINE = `uname -m                                            # arm64
sysctl -n hw.memsize | awk '{print $1/2^30 " GB"}'  # minne
df -h ~                                             # ledig disk`;

const INSTALL = `${NAV_PILOT_BREW_INSTALL}
${NAV_PILOT_BREW_UPGRADE}    # har du den fra før`;

const SET_UP = `nav-pilot alpha local init
nav-pilot alpha local status`;

const FIRST_SESSION = `nav-pilot config set client opencode
cd ~/kode/mitt-repo
nav-pilot`;

const FIRST_DECIDE = `echo "Legg til retry i klienten" | nav-pilot alpha decide \\
  "Does the commit message explain why the change was made, beyond describing what the diff already shows?" \\
  --options yes,no --evidence -`;

export default async function LokalIntro() {
  const { models } = await getLocalModels();
  const m = models.find((x) => x.default) ?? models[0];

  return (
    <DocPage
      label="Introduksjon"
      title="Kom i gang med lokal modell på Mac"
      description={`Du installerer nav-pilot, laster ned en kodemodell og bruker opencode til å delegere en oppgave til modellen på Macen din. Nedlastingen er på omtrent ${m.weights_gb + 1} GB.`}
      badge={
        <Tag variant="warning" size="small" className="uppercase tracking-wide">
          Alfa
        </Tag>
      }
      toc={TOC}
    >
      <div id="hva-du-far">
        <BodyLong>
          Med opencode kan hovedagenten i skyen delegere avgrensede oppgaver, som å opprette en testfil, til{" "}
          <code className={code}>local-worker</code>, en underagent som kjører på Macen din uten å bruke KI-kreditter.
          Med <code className={code}>nav-pilot alpha decide</code> stiller du den samme modellen et flervalgsspørsmål
          fra en hook eller et skript. Med oppsettet i denne guiden forlater spørsmålet og grunnlaget ikke maskinen. Ved
          delegering ser hovedagenten i skyen oppgaven den selv skrev, og det korte svaret fra den lokale modellen.
        </BodyLong>
      </div>
      <BodyLong>
        Alfa betyr at kommandoene ligger under <code className={code}>nav-pilot alpha</code> og kan endre seg uten
        varsel. Resten av nav-pilot er beta.
      </BodyLong>

      <section>
        <VStack gap="space-16">
          <LinkableHeading id="sjekk-maskinen" size="medium" level="2">
            1. Sjekk maskinen
          </LinkableHeading>
          <CodeBlock compact>{CHECK_MACHINE}</CodeBlock>
          <BodyLong>
            Du trenger Apple Silicon (<code className={code}>arm64</code>), minst {m.min_ram_gb} GB minne og omtrent{" "}
            {m.weights_gb + 1} GB ledig disk. Det er det <code className={code}>init</code> anslår å laste ned: vektene
            på {m.weights_gb} GB og omtrent 1 GB til Python-miljøet.
          </BodyLong>
          <BodyLong>
            Har Macen 64 GB minne eller mer, kan du etter oppsettet bytte til en større utgave av standardmodellen. Se{" "}
            <NextLink href="/nav-pilot/guider/lokal#modell-64-gb" className={linkClass}>
              Større modell for Macer med 64 GB
            </NextLink>
            . Hovedagenten delegerer ingen oppgaver til den ennå.
          </BodyLong>
          <BodyLong>
            Har du Linux, en Intel-Mac eller mindre minne, gå til{" "}
            <NextLink href="/nav-pilot/lokal/egen-server" className={linkClass}>
              Kom i gang med egen LLM-server
            </NextLink>
            .
          </BodyLong>
        </VStack>
      </section>

      <section>
        <VStack gap="space-16">
          {/* #kom-i-gang is the old anchor for this step. */}
          <div id="kom-i-gang">
            <LinkableHeading id="installer" size="medium" level="2">
              2. Installer
            </LinkableHeading>
          </div>
          <CodeBlock compact>{INSTALL}</CodeBlock>
          <BodyLong>
            Har du allerede gjort{" "}
            <NextLink href="/kom-i-gang" className={linkClass}>
              Kom i gang
            </NextLink>
            , hopp over dette steget.
          </BodyLong>
        </VStack>
      </section>

      <section>
        <VStack gap="space-16">
          <LinkableHeading id="sett-opp-modellen" size="medium" level="2">
            3. Sett opp modellen
          </LinkableHeading>
          <CodeBlock compact>{SET_UP}</CodeBlock>
          <BodyLong>
            <code className={code}>init</code> viser modellen, hva den krever, hva den laster ned og hvor den henter det
            fra. Så spør den før den starter. Er minnegrensen i macOS for lav, ber den om passordet ditt én gang for å
            heve den. Når den er ferdig, kjører serveren.
          </BodyLong>
          <BodyLong>
            <code className={code}>status</code> skal vise linjene <code className={code}>Model</code>,{" "}
            <code className={code}>Server</code> og <code className={code}>Wired limit</code> uten advarsler.
          </BodyLong>
          <BodyLong>
            Etter en omstart av maskinen kjører du <code className={code}>nav-pilot alpha local start</code>.
            Minnegrensen nullstilles ved omstart, så <code className={code}>start</code> spør før den hever den igjen.
          </BodyLong>
        </VStack>
      </section>

      <section>
        <VStack gap="space-16">
          <LinkableHeading id="forste-okt" size="medium" level="2">
            4. Første sesjon
          </LinkableHeading>
          <CodeBlock compact>{FIRST_SESSION}</CodeBlock>
          <BodyLong>
            Delegering krever opencode. I Copilot CLI gjelder valget av lokal modell hele sesjonen, også hovedagenten.
          </BodyLong>
          <BodyLong>
            Be om en ny fil, for eksempel «lag en enhetstest for <code className={code}>hentBruker</code>». Lager
            hovedagenten filen selv, stopper nav-pilot den og ber den delegere filen til{" "}
            <code className={code}>local-worker</code>. Når <code className={code}>local-worker</code> er ferdig, ber
            nav-pilot hovedagenten bygge prosjektet og kjøre testene. Små endringer gjør hovedagenten selv.
          </BodyLong>
          <BodyLong>
            Det koster mer AI Credits og tid enn å la skymodellen gjøre alt selv. Hvor mye som delegeres, styrer du med{" "}
            <NextLink href="/nav-pilot/guider/lokal#delegering" className={linkClass}>
              delegeringsnivået
            </NextLink>
            .
          </BodyLong>
          <BodyLong>
            Etterpå viser <code className={code}>nav-pilot alpha local status</code> at serveren fortsatt kjører, og
            linja <code className={code}>Log</code> viser hvor serverloggen ligger. Kjører ikke serveren når du starter,
            sier nav-pilot fra før sesjonen at den kommer til å gå helt i skyen, og gjentar etter sesjonen at den gjorde
            det.
          </BodyLong>
        </VStack>
      </section>

      <section>
        <VStack gap="space-16">
          <LinkableHeading id="forste-decide" size="medium" level="2">
            5. Første decide
          </LinkableHeading>
          <CodeBlock compact>{FIRST_DECIDE}</CodeBlock>
          <BodyLong>
            Du får en sannsynlighet per svar. Når serveren er varm, bruker modellen vanligvis under et halvt sekund.
            Neste steg er{" "}
            <NextLink href="/nav-pilot/lokal/decide" className={linkClass}>
              Din første decide-hook
            </NextLink>
            .
          </BodyLong>
        </VStack>
      </section>

      <section>
        <VStack gap="space-16">
          <LinkableHeading id="videre" size="medium" level="2">
            6. Veien videre
          </LinkableHeading>
          <Bullets>
            <li>
              <NextLink href="/nav-pilot/guider/lokal#delegering" className={linkClass}>
                Styr delegeringen
              </NextLink>
            </li>
            <li>
              <NextLink href="/nav-pilot/guider/lokal#bytte-lokal-modell" className={linkClass}>
                Bytte lokal modell
              </NextLink>
            </li>
            <li>
              <NextLink href="/nav-pilot/guider/feilsoking#lokal" className={linkClass}>
                Når den lokale modellen henger
              </NextLink>
            </li>
            <li>
              <NextLink href="/nav-pilot/forklaring/lokal-modell#malte-grenser" className={linkClass}>
                Hva den lokale modellen klarer
              </NextLink>
            </li>
          </Bullets>
          <Box background="neutral-soft" padding="space-16" borderRadius="8">
            <VStack gap="space-8">
              <Label size="small">Skru det av</Label>
              <CodeBlock compact>
                {`nav-pilot alpha local off     # alt går i skyen igjen, vektene blir liggende
nav-pilot alpha local purge   # viser hva som slettes, --yes sletter`}
              </CodeBlock>
            </VStack>
          </Box>
        </VStack>
      </section>

      <section>
        <VStack gap="space-16">
          <LinkableHeading id="eget-kjoremiljo" size="medium" level="2">
            Modeller med eget kjøremiljø
          </LinkableHeading>
          <BodyLong>
            Noen modeller trenger en nyere versjon av mlx-lm, programmet som kjører modellen, enn den nav-pilot ellers
            bruker. De får derfor sitt eget kjøremiljø. Den første er Qwen4 35B A3B (
            <code className={code}>qwen4-35b-a3b-4bit</code>), etterfølgeren til standardmodellen. Den krever en Mac med
            64 GB minne. Den blir aldri standard, så du må velge den selv:
          </BodyLong>
          <CodeBlock compact>
            {`nav-pilot alpha local use qwen4-35b-a3b-4bit
nav-pilot alpha local init      # installerer kjøremiljøet, laster ned vektene og starter serveren`}
          </CodeBlock>
          <BodyLong>
            <code className={code}>init</code> installerer det ekstra kjøremiljøet bare når du har valgt en slik modell.
            Det ligger i <code className={code}>~/.nav-pilot/local/runtimes/</code>, og{" "}
            <code className={code}>nav-pilot alpha local purge</code> fjerner det sammen med resten.
          </BodyLong>
          <BodyLong>
            Du trenger nav-pilot <code className={code}>2026.12.10-113753-c85f961</code> eller nyere. Eldre versjoner
            viser ikke modellen. Hva den klarer, står i{" "}
            <a
              href="https://github.com/navikt/mlx-workspace/blob/main/reports/2026-12-07-qwen4/report.md"
              className={linkClass}
            >
              rapporten om Qwen4
            </a>
            .
          </BodyLong>
        </VStack>
      </section>

      <section>
        <VStack gap="space-16">
          <LinkableHeading id="gode-til" size="medium" level="2">
            Hva lokale modeller er gode til
          </LinkableHeading>
          <BodyLong>
            Vi testet Qwen3.8 27B på avhengighetsoppgraderinger i eksempeltjenester for Go, npm, Gradle og .NET. Der
            oppgaven var avgrenset og tjenesten hadde tester og låsefil, gikk det bra: noen minutter per tjeneste, og
            alle testene ble grønne.
          </BodyLong>
          <BodyLong>
            Åpne konfigurasjonsendringer, som pinnede verktøyversjoner, image-tagger og versjoner i CI, gikk dårlig.
            Modellen fant på versjoner som ikke finnes, og blandet sammen verktøyversjoner. Slike endringer bør gjøres i
            skyen eller sjekkes av et menneske.
          </BodyLong>
          <BodyLong>Uansett hvem som gjør jobben: kjør testene og sjekk at de nye versjonene faktisk finnes.</BodyLong>
        </VStack>
      </section>

      <section>
        <VStack gap="space-16">
          <LinkableHeading id="lenker" size="medium" level="2">
            Les mer og gi tilbakemelding
          </LinkableHeading>
          <Bullets>
            <li>
              <NextLink href="/nyheter/nav-pilot-alpha-decide" className={linkClass}>
                Når du ikke trenger en agent, bare et svar
              </NextLink>{" "}
              (nyhetssak om decide)
            </li>
            <li>
              <NextLink href="/en/news/alpha-decide" className={linkClass}>
                When you need an answer, not an agent
              </NextLink>{" "}
              (samme sak på engelsk)
            </li>
            <li>
              <NextLink href="/nyheter/lokale-modeller-i-nav-pilot" className={linkClass}>
                Nyhetssaken om lokale modeller
              </NextLink>
            </li>
            <li>
              <NextLink href="/nav-pilot/forklaring/personvern" className={linkClass}>
                Personvern og telemetri
              </NextLink>
            </li>
            <li>
              Noe som ikke virker, eller et spørsmål du vil ha målt? Kjør{" "}
              <code className={code}>nav-pilot feedback</code> eller{" "}
              <a href="https://github.com/navikt/copilot/issues/new/choose" className={linkClass}>
                lag et issue i navikt/copilot
              </a>
              .
            </li>
          </Bullets>
        </VStack>
      </section>
    </DocPage>
  );
}
