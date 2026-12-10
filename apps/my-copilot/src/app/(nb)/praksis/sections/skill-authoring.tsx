import { BodyLong, HGrid, Link, ReadMore, VStack } from "@navikt/ds-react";
import { BookIcon, PuzzlePieceIcon, TerminalIcon } from "@navikt/aksel-icons";
import { CodeBlock } from "@/components/code-block";
import { LinkableHeading } from "@/components/linkable-heading";
import { Bullets, code } from "@/components/nav-pilot/doc-page";
import { NavCard } from "@/components/navigation/nav-card";

const SPEC = "https://agentskills.io/specification";
const BEST = "https://platform.claude.com/docs/en/agents-and-tools/agent-skills/best-practices";
const CREATOR = "https://github.com/anthropics/skills/blob/main/skills/skill-creator/SKILL.md";
const GH = "https://docs.github.com/en/copilot/concepts/agents/about-agent-skills";
const OPENCODE = "https://opencode.ai/docs/skills";
const VSCODE = "https://code.visualstudio.com/docs/copilot/customization/agent-skills";
const REPO = "https://github.com/navikt/copilot";

function Src({ href, children }: { href: string; children: string }) {
  return <Link href={href}>{children}</Link>;
}

export default function SkillAuthoring() {
  return (
    <VStack gap="space-32">
      <VStack gap="space-12">
        <LinkableHeading id="kort-fortalt" size="medium" level="2">
          Kort fortalt
        </LinkableHeading>
        <BodyLong>
          En skill er en mappe med en <code className={code}>SKILL.md</code> som gir agenten kunnskap om teamets kode,
          verktøy eller rutiner. Agenten ser bare navnet og beskrivelsen (<code className={code}>description</code>) før
          den bestemmer seg for å laste skillen. Beskrivelsen avgjør derfor om skillen blir brukt, og om den blir brukt
          når den ikke skal.
        </BodyLong>
        <BodyLong>
          Legg skillen i teamets repo under <code className={code}>.github/skills/&lt;navn&gt;/SKILL.md</code>. Formatet
          følger <Src href={SPEC}>Agent Skills-spesifikasjonen</Src>. Hva en skill er og når den passer, står i{" "}
          <Src href="/praksis/guide/skreddersy-med-skills-og-rules">Skreddersy med egne Skills og Rules</Src>, og
          skillen virker i Copilot CLI, VS Code og OpenCode.
        </BodyLong>
        <CodeBlock compact>
          {`---
name: kafka-konsument
description: Slik lager teamet Kafka-konsumenter med Rapids & Rivers (Kafka consumer, event-driven). Bruk når du lager eller endrer en konsument i dette repoet.
---

# Kafka consumers in this repo
...`}
        </CodeBlock>
        <LinkableHeading id="gjor-dette" size="small" level="3">
          Gjør dette
        </LinkableHeading>
        <Bullets>
          <li>
            Skriv i beskrivelsen både hva skillen gjør og når den skal brukes: «Bruk når …». Ta med de viktigste
            nøkkelordene på både norsk og engelsk. Skriv smalt, og si hva skillen ikke er for.
          </li>
          <li>
            Hold <code className={code}>SKILL.md</code> under 500 linjer og flytt detaljer til{" "}
            <code className={code}>references/</code>.
          </li>
          <li>Skriv det teamet gjør annerledes enn standarden. Det agenten kan fra før, trenger ikke stå der.</li>
          <li>
            Test før og etter hver endring av beskrivelsen, med forespørsler som skal treffe og nesten-treff som ikke
            skal.
          </li>
        </Bullets>
      </VStack>

      <VStack gap="space-12">
        <LinkableHeading id="beskrivelse" size="medium" level="2">
          Beskrivelsen: hva og når
        </LinkableHeading>
        <BodyLong>
          Agenten sammenligner forespørselen med beskrivelsen. Mangler «når», blir skillen brukt for sjelden. Er den for
          vid, blir den brukt for ofte: <code className={code}>klarsprak</code> sto for om lag 40 % av alle
          skill-innlastinger før beskrivelsen fikk en «ikke bruk»-setning (<Src href={`${REPO}/pull/1618`}>#1618</Src>).
        </BodyLong>
        <CodeBlock compact>
          {`description: Rapids & Rivers og Kafka-mønstre for Nav-applikasjoner (event-driven, Kafka consumer, schema). Bruk når du lager eller endrer en Kafka-konsument eller -produsent, eller designer et event-skjema.`}
        </CodeBlock>
        <ReadMore header="Detaljer og kilder" size="small">
          <Bullets>
            <li>
              Si både hva og når. Ta med ordene brukeren faktisk skriver: biblioteknavn, kommandoer og feilmeldinger.
              Kilder: <Src href={SPEC}>spesifikasjonen</Src>, <Src href={BEST}>Anthropic best practices</Src>.
            </li>
            <li>
              All informasjon om når skillen gjelder, hører hjemme i beskrivelsen, ikke i brødteksten. Kilde:{" "}
              <Src href={CREATOR}>skill-creator</Src>.
            </li>
            <li>
              Skills som lager filer eller kode, trenger ofte en sperre: «Bruk KUN når brukeren eksplisitt ber om … Ikke
              bruk for å forklare, gjennomgå eller feilsøke …». I vår måling falt utløsning på grensetilfeller fra 7 av
              10 til 0 av 10 med sperre, mens de riktige forespørslene fortsatt traff 3 av 3 (
              <Src href={`${REPO}/pull/618`}>#618</Src>). Effekten varierte mye mellom modeller.
            </li>
            <li>
              Et vidt nøkkelord trekker inn forespørsler skillen ikke er laget for. Da vi la «Bruk når …» til i 33
              skills, ble <code className={code}>playwright-testing</code> lastet for en Cypress-test fordi beskrivelsen
              nevnte ende-til-ende-tester (falsk utløsning 0 av 12 før, 3 av 12 etter på én modell).{" "}
              <code className={code}>security-owasp</code> ble lastet for oppgradering av npm-avhengigheter fordi den
              nevnte sårbarheter (<Src href={`${REPO}/pull/3907`}>#3907</Src>). Bind nøkkelordene til det skillen
              faktisk dekker.
            </li>
            <li>
              Skills som overlapper, konkurrerer om de samme forespørslene. I samme måling gikk generelle
              sikkerhetsspørsmål til <code className={code}>security-review</code> i stedet for{" "}
              <code className={code}>security-owasp</code>, og treffene på egne forespørsler falt fra 14 av 15 til 11 av
              15 på én modell og fra 10 av 10 til 8 av 10 på den andre (<Src href={`${REPO}/pull/3907`}>#3907</Src>). Si
              i hver beskrivelse hvordan agenten skiller dem.
            </li>
            <li>
              Alle beskrivelsene deler én kontekst. Vi har et tak på 8000 tegn til sammen for Navs felles skills (
              <Src href={`${REPO}/blob/main/scripts/check-harness-budget.py`}>check-harness-budget.py</Src>). Etter{" "}
              <Src href={`${REPO}/pull/3907`}>#3907</Src> er beskrivelsene 7695 tegn til sammen. Hold hver beskrivelse
              kort, og flytt detaljene til brødteksten.
            </li>
            <li>
              Maks 1024 tegn. Vår lint gir advarsel når beskrivelsen mangler «når» eller «when». Kilde:{" "}
              <Src href={SPEC}>spesifikasjonen</Src>.
            </li>
          </Bullets>
        </ReadMore>
      </VStack>

      <VStack gap="space-12">
        <LinkableHeading id="sprak" size="medium" level="2">
          Språk
        </LinkableHeading>
        <BodyLong>
          Utviklere i Nav skriver forespørsler på både norsk og engelsk. Skriv beskrivelsen på norsk, og ta med de
          viktigste nøkkelordene på engelsk også, for eksempel i parentes. Selve innholdet kan være på det språket
          teamet bruker i koden.
        </BodyLong>
      </VStack>

      <VStack gap="space-12">
        <LinkableHeading id="en-kilde" size="medium" level="2">
          Én kilde
        </LinkableHeading>
        <BodyLong>
          En regel som står to steder, glir fra hverandre. Skriv den enten i skillen eller i{" "}
          <code className={code}>AGENTS.md</code> og instruksjonsfilene, ikke begge. Vi hadde selv en instruksjon som ba
          agenten laste en skill i sju uker etter at skillen sa det motsatte, fra 12. oktober (
          <Src href={`${REPO}/pull/1618`}>#1618</Src>) til 2. desember 2026 (<Src href={`${REPO}/pull/3207`}>#3207</Src>
          ). Søk etter skillnavnet i repoet når du endrer når den skal brukes.
        </BodyLong>
      </VStack>

      <VStack gap="space-12">
        <LinkableHeading id="lengde" size="medium" level="2">
          Lengde og struktur
        </LinkableHeading>
        <BodyLong>
          Agenten leser beskrivelsen først, så <code className={code}>SKILL.md</code>, og bare ved behov filene i{" "}
          <code className={code}>references/</code>. En kort skill tar mindre plass i konteksten.
        </BodyLong>
        <ReadMore header="Detaljer og kilder" size="small">
          <Bullets>
            <li>
              Brødteksten skal være under 500 linjer og om lag 5000 tokens. Vår lint gir feil over grensene. Kilder:{" "}
              <Src href={SPEC}>spesifikasjonen</Src>, <Src href={BEST}>Anthropic best practices</Src>.
            </li>
            <li>
              Mappen kan ha <code className={code}>scripts/</code>, <code className={code}>references/</code> og{" "}
              <code className={code}>examples/</code> ved siden av <code className={code}>SKILL.md</code>. Bare{" "}
              <code className={code}>SKILL.md</code> er påkrevd. <code className={code}>name</code> i frontmatter må
              være likt mappenavnet. Kilde: <Src href={SPEC}>spesifikasjonen</Src>.
            </li>
            <li>
              Lenk til referanser ett nivå ned (<code className={code}>references/fil.md</code>). Kilde:{" "}
              <Src href={BEST}>Anthropic best practices</Src>.
            </li>
            <li>
              Referansefiler over 300 linjer får en innholdsfortegnelse øverst (
              <code className={code}>## Contents</code>). Vår lint gir advarsel. Kilde:{" "}
              <Src href={CREATOR}>skill-creator</Src>.
            </li>
            <li>
              Bruk overskrifter, nummererte steg og sjekklister. Skills med <code className={code}>review</code> i
              navnet slutter med <code className={code}>## Review contract</code> (
              <Src href={`${REPO}/issues/810`}>#810</Src>).
            </li>
            <li>
              Unngå påstander som går ut på dato, som «nyeste versjon er …». Kilde:{" "}
              <Src href={BEST}>Anthropic best practices</Src>.
            </li>
          </Bullets>
        </ReadMore>
      </VStack>

      <VStack gap="space-12">
        <LinkableHeading id="eksempler" size="medium" level="2">
          Eksempler og skript
        </LinkableHeading>
        <BodyLong>Vis agenten konkrete kommandoer og kodeblokker, og legg faste steg i skript den kan kjøre.</BodyLong>
        <ReadMore header="Detaljer og kilder" size="small">
          <Bullets>
            <li>
              Ta med konkrete kodeblokker og kommandoer. Kilde: <Src href={BEST}>Anthropic best practices</Src>.
            </li>
            <li>
              Pin GitHub Actions i eksempler til en full commit-SHA (<Src href={`${REPO}/pull/3203`}>#3203</Src>).
            </li>
            <li>
              Ta gjerne med skript agenten kan kjøre for å sjekke sitt eget arbeid. Er et steg deterministisk, legg det
              i et skript og si om agenten skal kjøre eller lese det, som{" "}
              <code className={code}>observability-debugging/obs-query.sh</code>. Kilde:{" "}
              <Src href={BEST}>Anthropic best practices</Src>.
            </li>
            <li>Skriv ned typiske forespørsler. De blir testtilfellene dine.</li>
          </Bullets>
        </ReadMore>
      </VStack>

      <VStack gap="space-12">
        <LinkableHeading id="testing" size="medium" level="2">
          Testing
        </LinkableHeading>
        <BodyLong>
          Lag tre forespørsler som skal utløse skillen, og to–tre nesten-treff som ikke skal. Kjør dem i Copilot CLI og
          se etter <code className={code}>● skill(&lt;navn&gt;)</code> i svaret. Copilot CLI skriver den linjen når
          agenten laster skillen (slik har vi observert det i{" "}
          <Src href={`${REPO}/blob/main/scripts/skill-selvutlosning-probe.sh`}>måleproben vår</Src>).
        </BodyLong>
        <ReadMore header="Detaljer og kilder" size="small">
          <Bullets>
            <li>
              Uten en forespørsel som skal treffe, vet du ikke om skillen i det hele tatt kan lastes. Kilder:{" "}
              <Src href={BEST}>Anthropic best practices</Src> (minst tre evalueringer),{" "}
              <Src href={CREATOR}>skill-creator</Src> (om lag 20 utløsningsspørringer).
            </li>
            <li>
              Vår måleprobe{" "}
              <Src href={`${REPO}/blob/main/scripts/skill-selvutlosning-probe.sh`}>skill-selvutlosning-probe.sh</Src>{" "}
              sammenligner to beskrivelser med samme forespørsler i et isolert oppsett. Bruk den som mal for en
              grundigere test.
            </li>
            <li>
              Test med modellene teamet faktisk bruker, helst to modellfamilier. Resultatet varierer mye mellom
              modeller.
            </li>
            <li>
              Mål før og etter når du endrer beskrivelsen. En «når»-setning gir flere treff, men også flere falske
              treff. I <Src href={`${REPO}/pull/3907`}>#3907</Src> ble tre av fem målte skills like gode eller bedre,
              mens to ble lastet når de ikke skulle.
            </li>
            <li>
              Nesten-treffene må være vanskelige. I vår første måling utløste ingen av dem skillen, trolig fordi de var
              for lette, så vi lagde et nytt sett (
              <Src href={`${REPO}/blob/main/docs/skill-evals/2026-12-09-baseline/README.md`}>første måling</Src>).
            </li>
            <li>
              Sett kostnadsrammen ut fra en liten prøvekjøring, ikke et anslag. Vi måtte heve taket tre ganger.
              Nesten-treffene kostet rundt 6 credits per kjøring på én modell, og 356 av 1756 credits gikk til kjøringer
              som budsjettsperren stoppet før de var ferdige (<Src href={`${REPO}/pull/3907`}>#3907</Src>).
            </li>
            <li>
              Vår <Src href={`${REPO}/blob/main/scripts/lint-skills.sh`}>lint-skills.sh</Src> sjekker navn, lengde,
              beskrivelse og lenker. Den er laget for oppsettet i navikt/copilot, men viser hvilke sjekker som er verdt
              å ha.
            </li>
          </Bullets>
        </ReadMore>
      </VStack>

      <VStack gap="space-12">
        <LinkableHeading id="versjoner-og-klienter" size="medium" level="2">
          Versjoner og klienter
        </LinkableHeading>
        <BodyLong>
          Skills publiseres samlet fra <code className={code}>main</code>, og{" "}
          <code className={code}>.github/skills</code> i repoet virker i alle klientene vi støtter.
        </BodyLong>
        <ReadMore header="Detaljer og kilder" size="small">
          <Bullets>
            <li>
              Skills publiseres fra <code className={code}>main</code> med en felles tagg for hele settet, ikke én
              versjon per skill (
              <Src href={`${REPO}/blob/main/.github/workflows/publish-skills.yaml`}>publish-skills.yaml</Src>
              ). <code className={code}>gh skill install</code> kan låse til en tagg. Kilde:{" "}
              <Src href={GH}>GitHub Docs</Src>.
            </li>
            <li>
              GitHub Copilot leter i <code className={code}>.github/skills</code>,{" "}
              <code className={code}>.agents/skills</code> og <code className={code}>~/.copilot/skills</code>. Kilde:{" "}
              <Src href={GH}>GitHub Docs</Src>.
            </li>
            <li>
              OpenCode leter i <code className={code}>.opencode/skills</code> og{" "}
              <code className={code}>~/.config/opencode/skills</code>, og viser ikke skills uten beskrivelse. Kilde:{" "}
              <Src href={OPENCODE}>OpenCode</Src>.
            </li>
            <li>
              VS Code bruker de samme stiene som Copilot. Kilde: <Src href={VSCODE}>VS Code</Src>.
            </li>
            <li>
              <code className={code}>.github/skills</code> i repoet virker i alle tre, og i Copilot cloud agent.
              Installerer du Navs felles skills med nav-pilot for repoet, havner de der også (
              <Src href={`${REPO}/blob/main/cli/nav-pilot/internal/provider/skills_dir.go#L54`}>skills_dir.go</Src>).
            </li>
          </Bullets>
        </ReadMore>
      </VStack>

      <VStack gap="space-12">
        <LinkableHeading id="bidra-til-navs-skills" size="medium" level="2">
          Bidra til Navs felles skills
        </LinkableHeading>
        <BodyLong>
          Skills som passer for mange team, ligger i <Src href={`${REPO}/tree/main/skills`}>navikt/copilot</Src> og
          installeres med nav-pilot. Der gjelder i tillegg:
        </BodyLong>
        <Bullets>
          <li>
            Innholdet skrives på engelsk, navn og beskrivelse på norsk (<Src href={`${REPO}/issues/179`}>#179</Src>).
          </li>
          <li>
            <code className={code}>metadata.json</code> har samme beskrivelse som <code className={code}>SKILL.md</code>{" "}
            og lister alle filer i mappen, også skript (<Src href={`${REPO}/pull/2204`}>#2204</Src>).
          </li>
          <li>
            Kjør <code className={code}>mise run generate</code> og så <code className={code}>mise check</code> fra
            roten (<Src href={`${REPO}/issues/769`}>#769</Src>). <code className={code}>mise run skills:lint</code>{" "}
            kjører lint og testene for den.
          </li>
          <li>
            Kortversjonen for agenter står i{" "}
            <Src href={`${REPO}/blob/main/docs/skill-authoring.md`}>docs/skill-authoring.md</Src>.
          </li>
        </Bullets>
      </VStack>

      <VStack gap="space-12">
        <LinkableHeading id="les-ogsa" size="medium" level="2">
          Les også
        </LinkableHeading>
        <HGrid columns={{ xs: 1, md: 3 }} gap="space-16">
          <NavCard
            href="/verktoy"
            icon={<PuzzlePieceIcon aria-hidden fontSize="1.75rem" />}
            title="Navs skills"
            description="Skills, agenter og instruksjoner du kan installere."
          />
          <NavCard
            href="/nav-pilot"
            icon={<TerminalIcon aria-hidden fontSize="1.75rem" />}
            title="nav-pilot"
            description="Installer og hold Navs felles skills oppdatert."
          />
          <NavCard
            href="/praksis/guide/skreddersy-med-skills-og-rules"
            icon={<BookIcon aria-hidden fontSize="1.75rem" />}
            title="Skreddersy med egne Skills og Rules"
            description="Instruksjoner, skills og agenter: hva du bruker når."
          />
        </HGrid>
      </VStack>
    </VStack>
  );
}
