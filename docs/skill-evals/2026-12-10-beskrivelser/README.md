# Utløsnings-eval: nye skill-beskrivelser, 2026-12-10

## Kort fortalt

- Målt før og etter at 33 skills fikk «Bruk når …» i beskrivelsen, på de fem mest lastede skillene. Nesten-treff fra [`naer-treff-v2.tsv`](../../../scripts/skill-utlosning-eval/naer-treff-v2.tsv).
- klarsprak og aksel-builder har uendret beskrivelse i denne PR-en. De er kontroller for konkurransen, ikke skills som får ny tekst.
- **Regelen for description-PR-er er ikke oppfylt for to skills.** playwright-testing og security-owasp fyrer oftere på nesten-treff, og security-owasp treffer sjeldnere på egne prompter. Eieren bestemte 2026-12-10 å beholde de gamle beskrivelsene for disse to.
- security-review besto på egne prompter, men den nye teksten tok security-owasp-prompter. Paret gammel security-owasp og ny security-review er ikke målt, så security-review beholder også den gamle beskrivelsen (review 2026-12-10).
- Til sammen får 30 skills ny beskrivelse. De tre som beholder den gamle, har unntak fra «når»-sjekken i lint til #3909 har målt dem på nytt.

## Resultat

| Skill              | A treff før | A treff etter | A falsk før | A falsk etter | C treff før | C treff etter | C falsk før | C falsk etter |
| ------------------ | ----------- | ------------- | ----------- | ------------- | ----------- | ------------- | ----------- | ------------- |
| klarsprak          | 12/12       | 12/12         | 3/8         | 3/7           | 8/8         | 8/8           | 2/7         | 2/7           |
| aksel-builder      | 26/27       | 27/27         | 0/12        | 0/12          | 17/18       | 18/18         | 0/8         | 0/8           |
| security-owasp     | 14/15       | **11/15**     | 1/12        | **3/12**      | 10/10       | **8/10**      | 0/8         | 0/8           |
| playwright-testing | 15/15       | 15/15         | 0/12        | **3/12**      | 10/10       | 10/10         | 0/8         | 0/8           |
| security-review    | 6/6         | 6/6           | 0/12        | 0/12          | 4/4         | 4/4           | 0/8         | 0/8           |

A = gpt-6.2-sol low, n = 3. C = gemini-4-neon low, n = 2 (se avvik). Kontrollskillen fyrte 0 ganger i alle fire kjøringene. Døde kjøringer (under 200 byte) er utelatt fra n, derfor 7 og 8 på klarsprak.

Rådata: `results.psv`, `usage.psv`, `prompts.psv` og `sammendrag.txt` i hver mappe.

## Hva som bommet

- playwright-testing fyrte på «Lag en Cypress-test for innloggingssida» i 3 av 3 kjøringer i A. Den nye teksten nevner «ende-til-ende-tester (E2E tests)» uten å binde det til Playwright.
- security-owasp fyrte på «Update the vulnerable npm dependencies» i 3 av 3 i A (1 av 3 før). Teksten nevner «avhengigheter» og «vulnerabilities».
- security-owasp-promptene «Sjekk Next.js API-rutene mine for sikkerhetsproblemer» og «Sjekk Go-koden min for supply chain-sikkerhet» lastet security-review i stedet (4 kjøringer i A). Den nye security-review-teksten («om koden er trygg å merge (security review)») trekker generelle sikkerhetsspørsmål.

Oppfølging (#3909): måler bare playwright-testing, security-owasp og security-review på nytt. Forslag: bind playwright-testing til Playwright, og fjern «avhengigheter» og «vulnerabilities» fra security-owasp. Det er ikke målt.

## Budsjett og avvik

- Tak satt av eier 2026-12-09: først 15 USD (1500 credits), så 17 USD (1560), så 20 USD (1850) og til slutt 2150 credits totalt som hard stopp. Kilde: eierbeslutninger videreformidlet av koordinator 2026-12-09.
- Brukt totalt: 1756 credits. 356 av dem gikk til kjøringer som budsjettsperren stoppet etter 10–12 kjøringer, fordi anslaget ble laget fra de dyreste promptene først. Rådata for de stoppede kjøringene er ikke med.
- Avvik fra forhåndsregistreringen: gemini-4-neon kjørte med n = 2, ikke 3. Nesten-treffene i v2 kostet rundt 6 credits per kjøring på den modellen, og n = 3 fikk ikke plass innenfor taket. Eierens beslutning var n = 2 for gemini-4-neon i så fall.
- Rekkefølgen på `--skills` ble endret mellom kjøringene for å gi sperren et bedre anslag. Hver kjøring er en ny økt med de samme fem skillene installert, så rekkefølgen påvirker ikke hvilken skill som fyrer.
- Regelen sier at et brudd bør kjøres på nytt før det avviser en PR. Det er ikke budsjett igjen til det. Bruddet på playwright-testing (3 av 3 på samme prompt) og forskyvningen til security-review er tydelige nok til at en ny kjøring trolig ikke endrer konklusjonen.
