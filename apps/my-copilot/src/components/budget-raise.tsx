"use client";

import {
  Accordion,
  BodyShort,
  Box,
  Button,
  Detail,
  HGrid,
  Heading,
  Link,
  List,
  ProgressBar,
  Select,
  Skeleton,
  Table,
  Tag,
  Textarea,
  VStack,
} from "@navikt/ds-react";
import { useCallback, useEffect, useRef, useState } from "react";
import {
  type Budget,
  type BudgetOptions,
  type BudgetProfile,
  type BudgetRaiseHistory,
  type Loaded,
  type RaiseResult,
  errorMessage,
  hasOwnBudget,
  raisesLeft,
  label,
  load,
  raiseAmount,
  raiseStatusLabels,
  raiseStatusVariant,
  raiseTime,
  statusLabel,
  usd,
} from "@/lib/budget-raise";
import { Errors, type FieldErrors, Message } from "@/components/form-feedback";
import { ProfileFields } from "@/components/profile-fields";
import { BudgetTipCard } from "@/components/budget-tip";
import { getBudgetTip, type BudgetTip } from "@/lib/budget-coaching";
import type { DailyCredits, UserMetricsSummary } from "@/lib/types";

// "AI Credits" stays as GitHub's name for the billing unit (ORDBOK.md).

const budgetYear = new Intl.DateTimeFormat("nb-NO", { year: "numeric", timeZone: "Europe/Oslo" });
const monthFmt = new Intl.DateTimeFormat("nb-NO", { month: "long", timeZone: "UTC" });
const historyLimit = 200; // copilot-api's listRaises limit.
const historyStatusHelp: Record<string, string> = {
  pending: "Vent litt og sjekk statusen her før du ber om nytt påfyll.",
  failed: "Påfyllet teller mot månedstaket. Sjekk statusen her før du ber om nytt påfyll.",
};

function Panel({ children }: { children: React.ReactNode }) {
  return (
    <Box
      as="section"
      background="default"
      borderColor="neutral-subtle"
      borderWidth="1"
      borderRadius="12"
      padding={{ xs: "space-16", md: "space-24" }}
    >
      {children}
    </Box>
  );
}

function Stat({ title, value, note }: { title: string; value: string; note?: string }) {
  return (
    <Box background="neutral-soft" borderRadius="8" padding="space-16" className="min-w-0">
      <VStack gap="space-4">
        <Detail textColor="subtle">{title}</Detail>
        <BodyShort size="large" weight="semibold">
          {value}
        </BodyShort>
        {note && <Detail textColor="subtle">{note}</Detail>}
      </VStack>
    </Box>
  );
}

function SkeletonPanel({ fields }: { fields: number }) {
  return (
    <Panel>
      <VStack gap="space-16">
        <Skeleton variant="text" width="10rem" height="2rem" />
        <Skeleton variant="text" width="80%" />
        <VStack gap="space-20" className="max-w-xl">
          {Array.from({ length: fields }, (_, i) => (
            <VStack key={i} gap="space-8">
              <Skeleton variant="text" width="14rem" />
              <Skeleton variant="rounded" height="3rem" />
            </VStack>
          ))}
          <Skeleton variant="rounded" width="9rem" height="3rem" />
        </VStack>
      </VStack>
    </Panel>
  );
}

/** Mirrors the loaded page (summary, stats, progress bar, raise form, profile) so nothing jumps when data arrives. */
export function BudgetSkeleton() {
  return (
    <>
      {/* Outside the busy container: screen readers skip announcements inside aria-busy. */}
      <span role="status" className="sr-only">
        Laster budsjett
      </span>
      <VStack gap="space-32" aria-busy="true">
        <VStack gap="space-12" aria-hidden>
          <Skeleton variant="text" width="9rem" height="2.5rem" />
          {["70%", "85%", "60%", "75%"].map((w) => (
            <Skeleton key={w} variant="text" width={w} />
          ))}
        </VStack>
        <VStack gap="space-16" aria-hidden>
          <Skeleton variant="text" width="13rem" height="2rem" />
          <HGrid columns={{ xs: 2, md: 4 }} gap="space-12">
            {[0, 1, 2, 3].map((i) => (
              <Skeleton key={i} variant="rounded" height="5.5rem" />
            ))}
          </HGrid>
          <Skeleton variant="rounded" height="1.5rem" />
          <Skeleton variant="text" width="50%" />
          <Skeleton variant="text" width="40%" />
        </VStack>
        <div aria-hidden>
          <SkeletonPanel fields={4} />
        </div>
        <div aria-hidden>
          <SkeletonPanel fields={2} />
        </div>
      </VStack>
    </>
  );
}

export function BudgetRaisePage() {
  const [budget, setBudget] = useState<Loaded<Budget>>();
  const [coaching, setCoaching] = useState<{ usage?: UserMetricsSummary; daily?: DailyCredits[] }>();
  const [history, setHistory] = useState<Loaded<BudgetRaiseHistory>>();
  const historyRequestId = useRef(0);
  const [options, setOptions] = useState<Loaded<BudgetOptions>>();
  const [profile, setProfile] = useState<Loaded<BudgetProfile>>();
  // Set from a refused raise, so «Kort fortalt» matches what the form just said.
  const [refused, setRefused] = useState<string>();

  const reloadBudget = useCallback(() => {
    load<Budget>("/api/budget").then(setBudget);
    const requestId = ++historyRequestId.current;
    load<BudgetRaiseHistory>("/api/budget/raises").then((result) => {
      if (requestId === historyRequestId.current) setHistory(result);
    });
  }, []);
  useEffect(() => {
    reloadBudget();
    load<BudgetOptions>("/api/budget/options").then(setOptions);
    load<BudgetProfile>("/api/budget/profile").then(setProfile);
  }, [reloadBudget]);

  useEffect(() => {
    let active = true;
    Promise.all([load<UserMetricsSummary>("/api/usage"), load<DailyCredits[]>("/api/credits")]).then(
      ([usage, daily]) => {
        if (active) {
          setCoaching({
            usage: "data" in usage ? usage.data : undefined,
            daily: "data" in daily ? daily.data : undefined,
          });
        }
      }
    );
    return () => {
      active = false;
    };
  }, []);

  if (!budget || !options || !profile) return <BudgetSkeleton />;

  const b = "data" in budget ? budget.data : undefined;
  const o = "data" in options ? options.data : undefined;
  const p = "data" in profile ? profile.data : undefined;
  const tip = coaching ? getBudgetTip({ ...coaching, budget: b, now: new Date() }) : null;

  return (
    <VStack gap="space-32">
      {tip && <BudgetTipCard tip={tip} />}
      <Summary budget={b} options={o} budgetError={"error" in budget ? budget.error : undefined} refused={refused} />
      {b && <Consumption budget={b} options={o} />}
      {o ? (
        <>
          <Panel>
            <RaiseSection budget={b} options={o} profile={p} tip={tip} onRaised={reloadBudget} onRefused={setRefused} />
          </Panel>
          <Panel>
            <ProfileSection
              options={o}
              profile={p}
              profileError={"error" in profile ? profile.error : undefined}
              onSaved={(np) => setProfile({ data: np })}
            />
          </Panel>
        </>
      ) : (
        <Message status="warning" title="Påfyll er ikke tilgjengelig akkurat nå">
          {"error" in options && options.error !== "budget_writes_unavailable"
            ? errorMessage(options.error)
            : "Du kan ikke fylle på eller endre profilen nå. Prøv igjen om litt."}
        </Message>
      )}
      <RaiseHistory history={history} />
    </VStack>
  );
}

function Summary({
  budget,
  options,
  budgetError,
  refused,
}: {
  budget?: Budget;
  options?: BudgetOptions;
  budgetError?: string;
  refused?: string;
}) {
  const state =
    refused === "own_budget" || (budget && hasOwnBudget(budget))
      ? "own"
      : refused === "cap_reached" || (options && raisesLeft(budget, options) === 0)
        ? "cap"
        : refused === "not_open"
          ? "closed"
          : !options
            ? "down"
            : "open";
  if (state === "own" && budget) return null;
  const raiseLine = {
    own: undefined,
    cap: "Du har nådd taket og kan ikke fylle på mer denne måneden.",
    closed: "Påfyll er ikke åpnet ennå. Når det åpner, fyller du på selv.",
    down: "Påfyll er ikke tilgjengelig akkurat nå. Prøv igjen om litt.",
    open: "Trenger du mer, fyller du på selv. Ingen godkjenner eller vurderer det.",
  }[state];
  return (
    <VStack gap="space-12">
      <Heading size="medium" level="2" id="kort-fortalt">
        Kort fortalt
      </Heading>
      <List>
        {!budget && <List.Item>Vi får ikke hentet budsjettet ditt nå. {errorMessage(budgetError)}</List.Item>}
        {raiseLine && <List.Item>{raiseLine}</List.Item>}
        {(state === "open" || state === "closed") && (
          <List.Item>Det er helt greit å fylle på. Å prøve ut og lære er en god grunn.</List.Item>
        )}
        {state !== "own" && <List.Item>1. i neste måned går budsjettet tilbake til standard.</List.Item>}
        {state !== "own" && (
          <List.Item>Skriv aldri personopplysninger eller saksopplysninger i fritekstfeltet.</List.Item>
        )}
      </List>
    </VStack>
  );
}

function Consumption({ budget, options }: { budget: Budget; options?: BudgetOptions }) {
  const capUsd = options?.capUsd;
  const consumed = budget.consumedAmount;
  const pct =
    budget.budgetAmount > 0 && typeof consumed === "number"
      ? Math.min(100, Math.round((consumed / budget.budgetAmount) * 100))
      : null;
  const left = options ? raisesLeft(budget, options) : null;
  const max = options ? Math.max(0, Math.ceil((options.capUsd - options.defaultUsd) / options.stepUsd)) : null;
  // A permanent budget has no ceiling and no raises.
  const own = hasOwnBudget(budget);
  return (
    <VStack gap="space-16">
      <Heading size="small" level="2" id="budsjettforbruk" tabIndex={-1}>
        Forbruk denne måneden
      </Heading>
      <HGrid columns={{ xs: 2, md: own ? 3 : 4 }} gap="space-12">
        <Stat
          title="Budsjett"
          value={usd(budget.budgetAmount)}
          note={capUsd && !own ? `Tak ${usd(capUsd)}` : undefined}
        />
        <Stat title="Brukt" value={typeof consumed === "number" ? usd(consumed) : "–"} />
        <Stat
          title="Igjen"
          value={typeof consumed === "number" ? usd(Math.max(0, budget.budgetAmount - consumed)) : "–"}
        />
        {!own && (
          <Stat title="Påfyll igjen denne måneden" value={left === null || max === null ? "–" : `${left} av ${max}`} />
        )}
      </HGrid>
      {pct !== null && (
        <VStack gap="space-8">
          <ProgressBar
            value={pct}
            valueMax={100}
            // Calm until close to the limit: warning from 80 %, danger only from 95 %.
            data-color={pct >= 95 ? "danger" : pct >= 80 ? "warning" : "accent"}
            aria-labelledby="forbruk-tekst"
          />
          <BodyShort id="forbruk-tekst">{pct} % av budsjettet i AI Credits er brukt.</BodyShort>
        </VStack>
      )}
      {pct === null && <BodyShort>Forbruket er ikke tilgjengelig ennå.</BodyShort>}
    </VStack>
  );
}

function RaiseHistory({ history }: { history?: Loaded<BudgetRaiseHistory> }) {
  const [openText, setOpenText] = useState<string>();
  const year = budgetYear.format(new Date());
  const title = `Påfyllene dine i ${year}`;
  const raises = history && "data" in history ? history.data.raises : undefined;
  const thisYear = (raises ?? [])
    .filter((r) => r.month.startsWith(`${year}-`))
    .sort((a, b) => b.month.localeCompare(a.month) || Date.parse(b.createdAt) - Date.parse(a.createdAt));
  const months = new Map<string, BudgetRaiseHistory["raises"]>();
  for (const raise of thisYear) {
    const rows = months.get(raise.month);
    if (rows) rows.push(raise);
    else months.set(raise.month, [raise]);
  }

  const content = !history ? (
    <BodyShort role="status">Laster påfyllene dine.</BodyShort>
  ) : !raises ? (
    <BodyShort>Vi får ikke vist påfyllene dine nå.</BodyShort>
  ) : !thisYear.length ? (
    <BodyShort>Du har ikke fylt på i år.</BodyShort>
  ) : (
    <VStack gap="space-16">
      {raises.length === historyLimit && thisYear.length === historyLimit && (
        <BodyShort>Viser de {historyLimit} nyeste påfyllene.</BodyShort>
      )}
      {Array.from(months, ([month, rows]) => (
        <div
          key={month}
          className="overflow-x-auto"
          tabIndex={0}
          role="region"
          aria-label={monthFmt.format(new Date(month))}
        >
          <Table size="small">
            <caption className="text-left font-semibold capitalize">{monthFmt.format(new Date(month))}</caption>
            <Table.Header>
              <Table.Row>
                <Table.HeaderCell scope="col">Tidspunkt</Table.HeaderCell>
                <Table.HeaderCell scope="col">Påfyll</Table.HeaderCell>
                <Table.HeaderCell scope="col">Formål</Table.HeaderCell>
                <Table.HeaderCell scope="col">Status</Table.HeaderCell>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {rows.map((r) => {
                const time = raiseTime(new Date(r.createdAt));
                const expanded = openText === r.id;
                return (
                  <Table.Row key={r.id}>
                    <Table.DataCell className="whitespace-nowrap">{time}</Table.DataCell>
                    <Table.DataCell className="whitespace-nowrap">{raiseAmount(r)}</Table.DataCell>
                    <Table.DataCell>
                      <VStack gap="space-4" align="start">
                        <div>
                          {label(r.category)}
                          <Detail textColor="subtle">{label(r.expectedValue)}</Detail>
                        </div>
                        {r.freeText ? (
                          <>
                            <Button
                              type="button"
                              size="xsmall"
                              variant="secondary"
                              aria-expanded={expanded}
                              aria-label={`${expanded ? "Skjul" : "Vis"} fritekst for påfyll ${time}`}
                              onClick={() => setOpenText(expanded ? undefined : r.id)}
                            >
                              {expanded ? "Skjul fritekst" : "Vis fritekst"}
                            </Button>
                            {expanded && (
                              <BodyShort className="whitespace-pre-wrap wrap-anywhere">{r.freeText}</BodyShort>
                            )}
                          </>
                        ) : (
                          <Detail textColor="subtle">–</Detail>
                        )}
                      </VStack>
                    </Table.DataCell>
                    <Table.DataCell>
                      <Tag size="xsmall" variant={raiseStatusVariant(r.status)}>
                        {raiseStatusLabels[r.status] ?? r.status}
                      </Tag>
                      {historyStatusHelp[r.status] && <Detail>{historyStatusHelp[r.status]}</Detail>}
                    </Table.DataCell>
                  </Table.Row>
                );
              })}
            </Table.Body>
          </Table>
        </div>
      ))}
    </VStack>
  );

  return thisYear.length > 5 ? (
    <Accordion>
      <Accordion.Item>
        <Accordion.Header>{title}</Accordion.Header>
        <Accordion.Content>{content}</Accordion.Content>
      </Accordion.Item>
    </Accordion>
  ) : (
    <VStack gap="space-12">
      <Heading size="small" level="2">
        {title}
      </Heading>
      {content}
    </VStack>
  );
}

function RaiseSection({
  budget,
  options,
  profile,
  tip,
  onRaised,
  onRefused,
}: {
  budget?: Budget;
  options: BudgetOptions;
  profile?: BudgetProfile;
  tip: BudgetTip | null;
  onRaised: () => void;
  onRefused: (code: string) => void;
}) {
  const [category, setCategory] = useState("");
  // Only a team the user picked here; otherwise the backend uses the profile team, also after a profile change.
  const [teamOverride, setTeamOverride] = useState("");
  const savedTeam = options.teams.some((t) => t.id === profile?.teamId) ? profile?.teamId : "";
  const teamId = teamOverride || savedTeam || "";
  const [expectedValue, setExpectedValue] = useState("");
  const [freeText, setFreeText] = useState("");
  const [errors, setErrors] = useState<FieldErrors>({});
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<{ ok: RaiseResult } | { error: string }>();
  // One key per raise, kept across retries of the same raise so a double click or retry gives one raise (F9).
  const key = useRef<string | null>(null);
  const lastBody = useRef("");
  const formRef = useRef<HTMLFormElement>(null);
  const summaryRef = useRef<HTMLDivElement>(null);
  const resultRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (Object.keys(errors).length) summaryRef.current?.focus();
  }, [errors]);
  useEffect(() => {
    if (result) resultRef.current?.focus();
  }, [result]);

  const ownBudget = budget ? hasOwnBudget(budget) : null;
  // A kept key means an unresolved raise: only «Prøv igjen» may send, so new input never replays the old body.
  const unresolved = Boolean(key.current && result);
  const left = raisesLeft(budget, options);
  const showForm = left !== 0 && !unresolved;
  // copilot-api refuses a raise without a saved profile (409 profile_required); say so before the user fills in the form.
  const needsProfile = !profile?.exists;

  const heading = (
    <Heading size="small" level="2" id="pafyll">
      Be om påfyll
    </Heading>
  );

  if (ownBudget) {
    return (
      <VStack gap="space-12">
        {heading}
        <Message status="announcement" title="Påfyll gjelder ikke for deg">
          {errorMessage("own_budget")}
        </Message>
      </VStack>
    );
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const next: FieldErrors = {};
    if (!category) next["pafyll-kategori"] = "Velg hva du skal bruke påfyllet til.";
    if (!expectedValue) next["pafyll-verdi"] = "Velg hva du forventer å få ut av det.";
    if (freeText.length > options.freeTextMax)
      next["pafyll-fritekst"] = `Fritekst kan være høyst ${options.freeTextMax} tegn.`;
    setErrors(next);
    if (Object.keys(next).length) return;
    if (!key.current) {
      key.current = crypto.randomUUID();
      lastBody.current = JSON.stringify({ category, teamId: teamOverride || undefined, expectedValue, freeText });
    }
    await send(false);
  }

  // Re-sends the unresolved raise with its key; copilot-api reconciles it, even at the ceiling.
  async function send(retry: boolean) {
    if (!key.current) return;
    setBusy(true);
    try {
      const res = await fetch("/api/budget/raises", {
        method: "POST",
        headers: { "Content-Type": "application/json", "Idempotency-Key": key.current },
        body: lastBody.current,
      });
      const body = await res.json().catch(() => ({}));
      if (res.ok) {
        const ok = body as RaiseResult;
        setResult({ ok });
        // Pending: GitHub's answer is unknown, so a retry must replay this raise, not start a new one.
        if (ok.raise?.status !== "pending") key.current = null;
        setCategory("");
        setExpectedValue("");
        setFreeText("");
        onRaised();
      } else {
        const code = (body as { error?: string }).error ?? "failed";
        setResult({ error: code });
        onRefused(code);
        // GitHub may have applied it: show the backend's real budget and raises.
        if (code === "github_error") onRaised();
        // A 4xx (including 429) on a new raise was refused before any raise was created, so clear the key.
        // A 5xx on a new raise may have created one, and a retry stays unresolved until the raise body resolves it.
        if (!retry && res.status < 500) key.current = null;
      }
    } catch {
      setResult({ error: "failed" });
    } finally {
      setBusy(false);
    }
  }

  return (
    <VStack gap="space-16">
      {heading}
      <BodyShort>
        {left === 0
          ? "Du har nådd taket og har ingen påfyll igjen denne måneden."
          : `Hvert påfyll gir ${usd(options.stepUsd)} ekstra ut måneden.`}
      </BodyShort>
      {needsProfile && left !== 0 && (
        <Message status="announcement" title="Lagre profilen først">
          Du må lagre team og rolle før du kan fylle på. <Link href="#profil">Gå til profilen</Link>.
        </Message>
      )}

      <div ref={resultRef} tabIndex={-1} aria-live="polite">
        {result && "ok" in result && <RaiseOutcome result={result.ok} />}
        {result && "error" in result && result.error === "github_error" && (
          // GitHub may have applied the raise even though it answered badly.
          <Message status="warning" title="Vi vet ikke om påfyllet gikk gjennom">
            Se forbruket øverst. Vent et par minutter og prøv igjen uten å laste inn siden på nytt, så sjekker vi det
            automatisk. Laster du inn siden, starter du et nytt påfyll.
          </Message>
        )}
        {result && "error" in result && result.error !== "github_error" && (
          <Message
            status={result.error === "cap_reached" || result.error === "not_open" ? "warning" : "error"}
            title="Du fikk ikke påfyll"
          >
            {errorMessage(result.error)}
          </Message>
        )}
      </div>

      {unresolved && (
        <div>
          <Button type="button" variant="secondary" onClick={() => send(true)} loading={busy}>
            Prøv igjen
          </Button>
        </div>
      )}

      {showForm && (
        <>
          {tip && <BudgetTipCard tip={tip} level="h3" />}
          <div>
            <Button type="button" variant="secondary" onClick={() => formRef.current?.focus()}>
              Fortsett til påfyll
            </Button>
          </div>
        </>
      )}
      {showForm && (
        <form ref={formRef} tabIndex={-1} aria-labelledby="pafyll" onSubmit={submit} noValidate>
          <fieldset disabled={needsProfile} className="contents">
            <VStack gap="space-20" className="max-w-xl">
              <Errors errors={errors} refEl={summaryRef} />
              <Select
                id="pafyll-kategori"
                disabled={needsProfile}
                label="Hva skal du bruke påfyllet til?"
                value={category}
                onChange={(e) => setCategory(e.target.value)}
                error={errors["pafyll-kategori"]}
              >
                <option value="">Velg kategori</option>
                {options.categories.map((c) => (
                  <option key={c} value={c}>
                    {label(c)}
                  </option>
                ))}
              </Select>
              <Select
                id="pafyll-team"
                disabled={needsProfile}
                label="Team"
                description="Påfyllet føres på dette teamet. Standard er teamet i profilen din."
                value={teamId}
                onChange={(e) => setTeamOverride(e.target.value)}
              >
                {!teamId && <option value="">Bruk teamet i profilen</option>}
                {options.teams.map((t) => (
                  <option key={t.id} value={t.id}>
                    {t.name}
                  </option>
                ))}
              </Select>
              <Select
                id="pafyll-verdi"
                disabled={needsProfile}
                label="Hva forventer du å få ut av det?"
                value={expectedValue}
                onChange={(e) => setExpectedValue(e.target.value)}
                error={errors["pafyll-verdi"]}
              >
                <option value="">Velg forventet verdi</option>
                {options.expectedValues.map((v) => (
                  <option key={v} value={v}>
                    {label(v)}
                  </option>
                ))}
              </Select>
              <Textarea
                id="pafyll-fritekst"
                disabled={needsProfile}
                label="Fortell mer (valgfritt)"
                description="For eksempel hva du jobber med eller vil prøve ut. Ikke skriv personopplysninger eller saksopplysninger, for teksten lagres med påfyllet."
                value={freeText}
                onChange={(e) => setFreeText(e.target.value)}
                maxLength={options.freeTextMax}
                error={errors["pafyll-fritekst"]}
              />
              <div>
                <Button type="submit" loading={busy} disabled={needsProfile}>
                  Fyll på {usd(options.stepUsd)}
                </Button>
              </div>
            </VStack>
          </fieldset>
        </form>
      )}
    </VStack>
  );
}

function ProfileSection({
  options,
  profile,
  profileError,
  onSaved,
}: {
  options: BudgetOptions;
  profile?: BudgetProfile;
  profileError?: string;
  onSaved: (p: BudgetProfile) => void;
}) {
  return (
    <VStack gap="space-16">
      <Heading size="small" level="2" id="profil">
        Profil
      </Heading>
      <BodyShort>
        Vi bruker svarene samlet, til å forstå hvordan Copilot brukes og styre budsjettet – ikke til å vurdere deg eller
        teamet ditt. Bare du og administratorer i team copilot ser svarene dine. Tekniske ledere vil bare se tall for
        grupper på minst fem personer.
      </BodyShort>
      {profile?.leftTeamId && (
        <Message status="announcement" title="Du er ikke lenger med i teamet du lagret">
          Du er ikke lenger i teamet «{profile.leftTeamId}», så påfyll føres på «Annet/ukjent». Velg et nytt team og
          lagre profilen.
        </Message>
      )}
      {profileError && (
        <Message status="warning" title="Vi får ikke hentet profilen din">
          {errorMessage(profileError)}
        </Message>
      )}
      <ProfileFields options={options} profile={profile} onSaved={onSaved} />
    </VStack>
  );
}

/** What a 200/201 from POST raises means. Success only when GitHub has the new budget (status applied). */
function RaiseOutcome({ result }: { result: RaiseResult }) {
  const status = result.dryRun ? "dry_run" : (result.raise?.status ?? "applied");
  if (status === "dry_run") {
    return (
      <Message status="announcement" title="Testkjøring: ingenting er endret i GitHub">
        Påfyllet er lagret som test. Budsjettet ditt i GitHub er uendret.
      </Message>
    );
  }
  if (status === "pending") {
    return (
      <Message status="announcement" title="Påfyllet venter på GitHub">
        Vi har registrert påfyllet, men vet ikke ennå om endringen gikk gjennom i GitHub. Vent et par minutter og prøv
        igjen uten å laste inn siden på nytt, så sjekker vi det automatisk. Laster du inn siden, starter du et nytt
        påfyll.
      </Message>
    );
  }
  if (status === "failed") {
    return (
      <Message status="error" title="Påfyllet feilet">
        {statusLabel("failed")}
      </Message>
    );
  }
  if (status !== "applied") {
    return (
      <Message status="warning" title="Påfyllet er ikke lagt inn">
        Status: {statusLabel(status)}.
      </Message>
    );
  }
  if (result.replayed || result.budgetUsd === undefined) {
    return (
      <Message status="success" title="Påfyllet er allerede registrert">
        Du har sendt dette påfyllet før. Sender du det igjen, får du ikke et nytt påfyll.
      </Message>
    );
  }
  const left = result.raisesLeft ?? 0;
  return (
    <Message status="success" title="Du har fått påfyll">
      Budsjettet ditt er nå {usd(result.budgetUsd)} ut måneden. Du kan fylle på {left} {left === 1 ? "gang" : "ganger"}{" "}
      til. Det kan ta noen minutter før GitHub bruker det nye budsjettet.
    </Message>
  );
}
