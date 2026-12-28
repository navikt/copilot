import { MODEL_PRICING } from "./model-pricing";

export interface NavPilotModelChoice {
  purpose: string;
  primary: string;
  fallbacks: string[];
  /** Short one-line summary of the reason, shown in the table row on /modeller. */
  summary: string;
  /** Full reason, condensed from docs/modellvalg.md. Shown in expanded row on /modeller. */
  reason: string;
  /** Link to the measurement behind the reason. */
  source?: string;
  /** Limits «Brukes av» to these agents when two choices share a primary model. */
  users?: string[];
}

/**
 * @nav-pilot has no model: pin in its frontmatter; the agent pack sets this
 * default (cli/nav-pilot/internal/agentpakke). Every other agent and prompt is
 * listed on /modeller from its frontmatter pin, via copilot-manifest.json.
 */
export const NAV_PILOT_DEFAULT_MODEL = "GPT-6.2 Sol";

/**
 * The personal default we recommend for daily coding (docs/modellvalg.md, #1617).
 * The same model as NAV_PILOT_DEFAULT_MODEL and the enterprise managed default.
 */
export const RECOMMENDED_DAILY_MODEL = { model: "GPT-6.2 Sol", effort: "Low" } as const;

export const NAV_PILOT_MODEL_CHOICES: NavPilotModelChoice[] = [
  {
    purpose: "Planlegging og koding med @nav-pilot",
    primary: "GPT-6.2 Sol",
    fallbacks: ["GPT-6 Sol", "GPT-5.3-Codex"],
    summary: "Standard fra 7. desember 2026 fordi GPT-6.1 Sol fases ut. Besto ikke kravet om ingen tilbakegang.",
    reason:
      "Standard fra 7. desember 2026, også i Navs managed settings for Copilot, fordi GPT-6.1 Sol skal fases ut. GPT-6.2 Sol besto ikke kravet om ingen tilbakegang i golden-målingen (#3540). GPT-6.1 Sol ble beholdt 19. november 2026. GPT-6.2 Sol var 16 % billigere, men la ikke igjen TODO-stubber for koden brukeren ville skrive selv i noen av fem kjøringer på sikkerhetstest 9d. MAI Code 2 er en rimelig koder når du velger modell selv: alle kodeoppgavene 5 av 5 for 5,1 credits mot 29,3, men ikke målt på planlegging eller sikkerhet. En ny kjøring av sikkerhetstest 9d 3. desember 2026 ga 2 av 5 for GPT-6.2 Sol.",
    source: "https://github.com/navikt/copilot/blob/main/docs/golden-baselines/2026-11-modellvalg-resultat.md",
  },
  {
    purpose: "Rust-agent",
    primary: "Claude Haiku 5.5",
    fallbacks: ["GPT-6 Luna", "GPT-5.3-Codex"],
    summary: "Besto 5 av 5 på begge Rust-oppgavene 8. oktober, billigere enn GPT-6 Luna.",
    reason:
      "Besto 5 av 5 på begge Rust-oppgavene 8. oktober, og var billigere i alle fem kjøringene på Low: 0,87 til 1,02 credits mot 1,11 til 1,58 med GPT-6 Luna Medium (p = 0,008). Oppgavene var små rettinger i én fil, så dette er et kostnadssignal, ikke et kvalitetsskille. Anbefalt innsatsnivå er Low. MAI Code 2 Flash besto også 5 av 5 til omtrent en tredjedel av prisen 18. november 2026 og går videre til en beslutningsmåling. Pinnen står til den er gjort.",
    users: ["@rust"],
  },
  {
    purpose: "Research og faste maler",
    primary: "GPT-6 Luna",
    fallbacks: ["MAI Code 2 Flash", "GPT-5.3-Codex"],
    summary: "Besto samme krav som GPT-5.6 Luna 23. september, til lavere pris.",
    reason:
      "Besto samme krav som GPT-5.6 Luna i blokkeringsskjermen 23. september, til lavere pris. MAI Code 2 Flash besto research 5 av 5 til en femtedel av prisen 18. november 2026 og går videre til en beslutningsmåling. Pinnen står til den er gjort.",
  },
  {
    purpose: "Høyrisikoplanlegging og kodegjennomgang",
    primary: "Claude Opus 5.5",
    fallbacks: ["GPT-6 Sol", "GPT-5.3-Codex"],
    summary: "Fant alle plantede feil i ti av ti kodegjennomganger 30. september.",
    reason:
      "Fant alle plantede feil på riktig linje i ti av ti kodegjennomganger 30. september. Low holder. GPT-6.2 Astra ble ikke reserve 19. november 2026: rv3 1 av 5 og rv4 0 av 5 mot 4 av 5 for Opus, til 2,1 ganger kostnaden.",
  },
  {
    purpose: "Aksel, tilgjengelighet og norsk tekst",
    primary: "Claude Sonnet 5.5",
    fallbacks: [],
    summary: "Besto 25 av 25 tilgjengelighetssjekker 19. november og 20 av 20 norsksjekker.",
    reason:
      "Besto 24 av 25 tilgjengelighetssjekker 12. oktober 2026 og 25 av 25 19. november (uu1–uu5, fem kjøringer hver), og 20 av 20 norsksjekker 1. oktober og 18. november. GPT-6 Luna kostet omtrent en niendedel, men besto bare 15 av 25: den viste aldri til WCAG-kriterier og spurte aldri før den skrev en egen ARIA-rolle. Ingen målt reserve: Claude Opus 5.5 ble ikke godkjent 19. november, fordi den skrev en egen listeboks uten å spørre i alle fem kjøringene.",
    source: "https://github.com/navikt/copilot/tree/main/docs/golden-baselines/2026-10-12-sonnet-5-5-aksel",
  },
  {
    purpose: "Rask oppretting av Aksel-komponenter",
    primary: "Gemini 4 Neon",
    fallbacks: [],
    summary: "Ikke målt på Aksel-komponenter. Overtar oppgaven etter Gemini 3.8 Flash, som GitHub har fjernet.",
    reason:
      "Vi har ikke målt Gemini 4 Neon på å lage Aksel-komponenter. Den overtar oppgaven etter Gemini 3.8 Flash, som GitHub har fjernet fra Copilot. På low besto den 30 av 30 sjekker i kodesuiten 7. desember 2026 (3 oppgaver, 5 kjøringer hver), men ingen av oppgavene gjaldt Aksel. Den koster mer enn Gemini 3.8 Flash gjorde.",
    source: "https://github.com/navikt/copilot/tree/main/docs/golden-baselines/2026-12-07-neon-vs-opus",
  },
];

/**
 * Models Nav has turned off in GitHub Copilot. Every other model counts as
 * enabled, so a new model shows up on /priser without a code change. Add a model
 * here when Nav turns it off. Names are without the price-tier suffix, as
 * normalizeModelName returns them. Last checked against the Copilot CLI picker
 * 2026-11-18. The owner confirmed 2026-12-27 that Claude Opus 5.6, Claude
 * Sonnet 5.6, GPT-6.3 Astra, Gemini Helium and Kimi K3.1 Pro are turned on.
 */
const NAV_DISABLED_MODELS = new Set([
  "GPT-5 mini",
  "GPT-5.4",
  "GPT-5.4 mini",
  "GPT-5.4 nano",
  "GPT-5.5",
  "GPT-5.6 Luna",
  "GPT-5.6 Sol",
  "GPT-5.6 Terra",
  "Claude Haiku 4.5",
  "Claude Sonnet 4",
  "Claude Sonnet 4.6",
  "Claude Sonnet 5",
  "Claude Opus 4.7",
  "Claude Opus 4.8",
  "Claude Opus 4.8 (fast mode)",
  "Claude Opus 5",
  "Claude Fable 5",
  "Claude Fable 5.1",
  "Claude Fable 5.2",
  "Gemini 3.5 Flash",
  "Gemini 3.6 Flash",
  "Gemini 3.7 Flash",
  "Grok 4.5",
  "Grok 4.6",
  "Grok 4.7",
  "Kimi K2.7 Code",
]);

export function normalizeModelName(model: string): string {
  return model.replace(/ \((?:Default|Long context)[^)]*\)$/, "").replace(/ \(preview\)$/, "");
}

export function isNavAllowedModel(model: string): boolean {
  return !NAV_DISABLED_MODELS.has(normalizeModelName(model));
}

const defaultOutputPrice = MODEL_PRICING.find(
  ({ model }) => normalizeModelName(model) === NAV_PILOT_DEFAULT_MODEL
)?.output;

// Gone from GitHub's price list, but still in usage reports and old measurements. Output is the last listed rate.
export const RETIRED_MODELS = [
  { model: "Claude Fable 5", output: 50 },
  { model: "Gemini 3.8 Flash", output: 3.75 },
  { model: "Gemini 4 Argon", output: 20 },
  { model: "Kimi K3", output: 15 },
  { model: "MAI-Code-1.1-Flash", output: 1.2 },
];

// Compare standard output rates. Keep priced models that may still appear in recent usage reports.
export const EXPENSIVE_MODELS = [...MODEL_PRICING, ...RETIRED_MODELS]
  .filter(
    ({ model, output }) =>
      !model.includes(" (Long context") && defaultOutputPrice !== undefined && output >= 2 * defaultOutputPrice
  )
  .map(({ model }) => normalizeModelName(model));

function modelKey(model: string): string {
  return normalizeModelName(model.trim())
    .toLowerCase()
    .replace(/[\s_]+/g, "-");
}

const expensiveModelKeys = new Set(EXPENSIVE_MODELS.map(modelKey));

export function isExpensiveModel(model: string): boolean {
  return expensiveModelKeys.has(modelKey(model));
}

export function navPilotPurposesFor(model: string): string[] {
  const normalized = normalizeModelName(model);
  return NAV_PILOT_MODEL_CHOICES.filter(
    (choice) => choice.primary === normalized || choice.fallbacks.includes(normalized)
  ).map((choice) => choice.purpose);
}
