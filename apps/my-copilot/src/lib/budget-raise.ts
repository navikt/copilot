// Types, labels and messages for /min-side/budsjett. The contract is copilot-api's
// budget raise endpoints (copilot#2704); the design is copilot-intern
// kostnadsinnsikt/prd-budsjett-og-paafyll.md. No server imports: the page is a client component.

export interface BudgetRaise {
  id: string;
  createdAt: string;
  amountUsd: number;
  budgetSetUsd?: number | null;
  category: string;
  teamId: string;
  expectedValue: string;
  freeText?: string | null;
  status: string;
}

export interface BudgetRaiseHistory {
  raises: (BudgetRaise & { month: string })[];
}

export interface Budget {
  budgetAmount: number;
  consumedAmount: number | null;
  budgetKnown?: boolean;
  consumedKnown?: boolean;
  isOverride: boolean;
  defaultBudget: number;
  /** Missing or null when copilot-api could not read them. */
  raises?: BudgetRaise[] | null;
}

export interface BudgetOptions {
  roles: string[];
  categories: string[];
  expectedValues: string[];
  teams: { id: string; name: string }[];
  stepUsd: number;
  capUsd: number;
  defaultUsd: number;
  freeTextMax: number;
}

export interface BudgetProfile {
  teamId: string;
  role: string;
  exists: boolean;
  /** First visit only: the one GitHub team the user is in, if any. */
  suggestedTeamId?: string;
  /** A saved team the user is no longer in; teamId is then «annet». */
  leftTeamId?: string;
}

export interface RaiseResult {
  raise?: BudgetRaise;
  /** True when the same idempotency key was already used: only `raise` is set. */
  replayed?: boolean;
  budgetUsd?: number;
  expiresAt: string;
  raisesLeft?: number;
  dryRun?: boolean;
}

const BENEFIT_LABELS: Record<string, string> = {
  spare_tid: "Spare tid",
  levere_raskere: "Levere raskere",
  bedre_kvalitet: "Bedre kvalitet",
  laere: "Lære",
  utforske: "Utforske",
  annet: "Annet",
};

export const benefitLabel = (code: string) => (Object.hasOwn(BENEFIT_LABELS, code) ? BENEFIT_LABELS[code] : code);

const LABELS: Record<string, string> = {
  // Roles
  utvikler: "Utvikler",
  designer: "Designer",
  produkteier: "Produkteier",
  leder: "Leder",
  analytiker: "Analytiker",
  // Categories
  koding: "Koding",
  feilsoking: "Feilsøking",
  testing: "Testing",
  dokumentasjon: "Dokumentasjon",
  analyse_data: "Analyse og data",
  laering: "Læring",
  ...BENEFIT_LABELS,
};

/** Norwegian label for a code from the options list; unknown codes show as they are. */
export const label = (code: string) => LABELS[code] ?? code;

const STATUS: Record<string, string> = {
  applied: "Lagt inn i GitHub",
  pending: "Venter på GitHub",
  failed: "Feilet. Prøv igjen, eller ta kontakt i #ki-produktutvikling-diskusjon.",
  dry_run: "Testkjøring, ikke lagt inn",
  expired: "Ikke lagt inn før månedsslutt",
};
export const statusLabel = (status: string) => STATUS[status] ?? status;

export const raiseStatusLabels: Record<string, string> = {
  applied: "Aktiv",
  pending: "Venter",
  failed: "Feilet",
  expired: "Utløpt",
  dry_run: "Prøvekjøring",
};

const raiseStatusVariants: Partial<Record<string, "success" | "warning" | "error">> = {
  applied: "success",
  pending: "warning",
  failed: "error",
};

export const raiseStatusVariant = (status: string) => raiseStatusVariants[status] ?? "neutral";

const raiseTimeFmt = new Intl.DateTimeFormat("nb-NO", {
  day: "numeric",
  month: "numeric",
  hour: "2-digit",
  minute: "2-digit",
  timeZone: "Europe/Oslo",
});

export const raiseTime = (date: Date) => raiseTimeFmt.format(date).replace(".,", "");

export function raiseAmount({
  amountUsd,
  budgetSetUsd,
  status,
}: Pick<BudgetRaise, "amountUsd" | "budgetSetUsd" | "status">) {
  const amount = `+${usd(amountUsd)}`;
  if (typeof budgetSetUsd !== "number") return amount;
  const target = usd(budgetSetUsd);
  if (status === "applied" || status === "expired") return `+${amountUsd} → ${target}`;
  return `${amount}, mål ${target}`;
}

const ERRORS: Record<string, string> = {
  not_open: "Påfyll er ikke åpnet ennå.",
  cap_reached: "Du har nådd taket for denne måneden. Budsjettet går tilbake til standard 1. i neste måned.",
  own_budget:
    "Du har et eget fast budsjett, så påfyll gjelder ikke deg. Trenger du mer, spør i #ki-produktutvikling-diskusjon.",
  profile_required: "Lagre team og rolle under «Profil» før du ber om påfyll.",
  forbidden: "Du har ikke en aktiv Copilot-lisens. Påfyll krever lisens.",
  no_github_account: "Vi fant ikke GitHub-brukeren din. Sjekk at Nav-kontoen er koblet til GitHub.",
  budget_writes_unavailable: "Påfyll er ikke tilgjengelig akkurat nå. Prøv igjen om litt.",
  raise_in_progress: "Vi behandler et annet påfyll for deg nå. Prøv igjen om noen minutter.",
  unauthorized: "Du er logget ut. Last inn siden på nytt for å logge inn.",
  rate_limited: "Du har sendt mange forespørsler. Vent ett minutt og prøv igjen.",
  github_error:
    "GitHub svarte ikke som forventet. Påfyllet kan være registrert. Sjekk historikken før du prøver igjen.",
  invalid_request: "Noe i skjemaet ble ikke godtatt. Sjekk feltene og prøv igjen.",
};
/** What to tell the user for an error code from /api/budget/*. */
export const errorMessage = (code: string | undefined) =>
  (code && ERRORS[code]) ?? "Noe gikk galt. Prøv igjen om litt.";

/**
 * A fixed individual budget someone else set: GitHub reports an override, but
 * none of this month's raises is ours. Unknown (null) when the raises are missing.
 */
export function hasOwnBudget(b: Budget): boolean | null {
  if (!b.isOverride) return false;
  if (!b.raises) return null;
  return !b.raises.some((r) => r.status === "applied" || r.status === "pending");
}

// Raises that count against the ceiling, as copilot-api counts them (F7).
const COUNTED = ["pending", "applied", "failed"];

/**
 * Raises left this month, computed the way copilot-api does: the base is the
 * default budget plus one step per counted raise, not GitHub's current budget
 * (which can differ, e.g. during rollout). Null when the raises are unknown;
 * then the server decides.
 */
export function raisesLeft(b: Budget | undefined, o: BudgetOptions): number | null {
  if (!b?.raises) return null;
  const counted = b.raises.filter((r) => COUNTED.includes(r.status)).length;
  return Math.max(0, Math.ceil((o.capUsd - o.defaultUsd - o.stepUsd * counted) / o.stepUsd));
}

export const usd = (n: number) => `${Math.round(n).toLocaleString("nb-NO")} USD`;

export type Loaded<T> = { data: T } | { error: string };

/** GET a JSON endpoint; never throws, so a caller can fail open on { error }. */
export async function load<T>(url: string): Promise<Loaded<T>> {
  try {
    const res = await fetch(url, { cache: "no-store" });
    const body = await res.json().catch(() => ({}));
    return res.ok ? { data: body as T } : { error: (body as { error?: string }).error ?? "failed" };
  } catch {
    return { error: "failed" };
  }
}
