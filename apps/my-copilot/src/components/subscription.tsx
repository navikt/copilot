"use client";

import React, { useState, useEffect } from "react";
import {
  Button,
  Alert,
  Box,
  VStack,
  HGrid,
  Heading,
  BodyShort,
  Detail,
  Link,
  Tag,
  Skeleton,
  ProgressBar,
} from "@navikt/ds-react";
import { User } from "@/lib/auth";
import { formatNumber } from "@/lib/format";
import { chartBoxClass } from "@/lib/chart-utils";
import type { UserMetricsSummary, DailyCredits } from "@/lib/types";
import { type BudgetOptions, type BudgetProfile, load } from "@/lib/budget-raise";
import { Message } from "@/components/form-feedback";
import { ProfileFields } from "@/components/profile-fields";
import dynamic from "next/dynamic";

// "AI" stays in the AI credit wording: AI credits is GitHub's name for the billing unit. Other Norwegian text says KI.

const DailyCreditsChart = dynamic(() => import("@/components/charts/DailyCreditsChart"), {
  ssr: false,
  // Match DailyCreditsChart container height so loading does not shift layout.
  loading: () => (
    <div className={chartBoxClass}>
      <Skeleton variant="rectangle" height="100%" />
    </div>
  ),
});

interface BudgetData {
  budgetAmount: number;
  consumedAmount: number | null;
  isOverride: boolean;
  defaultBudget: number;
}

interface SubscriptionDetailsProps {
  icanhazcopilot: boolean;
  subscription: {
    plan_type: string;
    pending_cancellation_date: string | null;
    updated_at: string | null;
    last_activity_at: string | null;
    last_activity_editor: string;
  };
  githubUsername: string | null;
}

async function updateCopilotSubscription(action: "activate" | "deactivate") {
  return await fetch("/api/copilot", {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
    },
    body: JSON.stringify({ action }),
  });
}

const SubscriptionActionButton: React.FC<{
  subscription: SubscriptionDetailsProps["subscription"] | null;
  onClick: () => void;
  isLoading?: boolean;
}> = ({ subscription, onClick, isLoading }) => {
  let buttonColor:
    | "secondary"
    | "primary"
    | "primary-neutral"
    | "secondary-neutral"
    | "tertiary"
    | "tertiary-neutral"
    | "danger"
    | undefined = "secondary";
  let buttonText: string;
  let disabled = false;

  if (subscription?.pending_cancellation_date) {
    // IMPORTANT: Button MUST be disabled when cancellation is pending.
    // Without this, clicking the "danger" button would POST /activate (because
    // the deactivate branch requires !pending_cancellation_date), silently
    // re-activating the seat and cancelling the cancellation with zero feedback.
    buttonColor = "secondary-neutral";
    buttonText = "Avslutter Copilot…";
    disabled = true;
  } else if (subscription?.updated_at) {
    buttonColor = "danger";
    buttonText = "Deaktiver Copilot";
  } else {
    buttonColor = "primary";
    buttonText = "Aktiver Copilot";
  }

  return (
    <Button variant={buttonColor} onClick={onClick} disabled={disabled || isLoading} loading={isLoading}>
      {buttonText}
    </Button>
  );
};

const PROFILE_PURPOSE =
  "Vi bruker svarene samlet, til å forstå hvordan Copilot brukes – ikke til å vurdere deg eller teamet ditt.";

/**
 * The shared profile is voluntary (#3225): an optional step before activation, a nudge for seat holders
 * without one. It loads on its own and renders nothing if options or profile fail, so the seat UI never
 * waits for or depends on the profile store.
 */
const SeatProfile: React.FC<{ hasSeat: boolean }> = ({ hasSeat }) => {
  const [data, setData] = useState<{ options: BudgetOptions; profile: BudgetProfile } | null>(null);
  const [saved, setSaved] = useState(false);

  useEffect(() => {
    let cancelled = false;
    Promise.all([load<BudgetOptions>("/api/budget/options"), load<BudgetProfile>("/api/budget/profile")]).then(
      ([o, p]) => {
        if (!cancelled && "data" in o && "data" in p && !p.data.exists) setData({ options: o.data, profile: p.data });
      }
    );
    return () => {
      cancelled = true;
    };
  }, []);

  if (!data) return null;
  if (saved) {
    return (
      <Message status="success" title="Takk!">
        Du kan endre rolle og team på <Link href="/min-side/budsjett">budsjettsiden</Link>.
      </Message>
    );
  }
  const fields = <ProfileFields options={data.options} profile={data.profile} onSaved={() => setSaved(true)} />;

  if (hasSeat) {
    return (
      <VStack gap="space-8">
        <Message status="announcement" title="Fortell oss rolle og team">
          Det er frivillig. {PROFILE_PURPOSE}
        </Message>
        {fields}
      </VStack>
    );
  }
  return (
    <VStack gap="space-8">
      <Heading size="xsmall" level="4">
        Valgfritt: fortell oss rolle og team
      </Heading>
      <BodyShort size="small">{PROFILE_PURPOSE} Du kan aktivere Copilot uten å svare.</BodyShort>
      {fields}
    </VStack>
  );
};

const SubscriptionDetails: React.FC<{ user: User; showGroups?: boolean }> = ({ user, showGroups = false }) => {
  const [loading, setLoading] = useState<boolean>(true);
  // Usage and credits need the GitHub username, so they load in a second round.
  // A separate flag lets the subscription and budget cards render without waiting for it.
  const [usageLoading, setUsageLoading] = useState<boolean>(true);
  const [budgetLoading, setBudgetLoading] = useState<boolean>(true);
  const [eligibility, setEligible] = useState<boolean>(false);
  const [subscription, setCopilotSubscription] = useState<SubscriptionDetailsProps["subscription"] | null>(null);
  const [githubUsername, setGitHubUsername] = useState<string | null>(null);
  const [subscriptionError, setSubscriptionError] = useState<string | null>(null);
  const [errorTraceId, setErrorTraceId] = useState<string | null>(null);
  const [needsGitHubLink, setNeedsGitHubLink] = useState<boolean>(false);
  const [budget, setBudget] = useState<BudgetData | null>(null);
  const [budgetNeedsLink, setBudgetNeedsLink] = useState<boolean>(false);
  const [usageMetrics, setUsageMetrics] = useState<UserMetricsSummary | null>(null);
  const [dailyCredits, setDailyCredits] = useState<DailyCredits[] | null>(null);
  const [mutating, setMutating] = useState<boolean>(false);
  const [mutationError, setMutationError] = useState<string | null>(null);

  const fetchSubscription = async () => {
    setLoading(true);
    try {
      const response = await fetch("/api/copilot");
      const data = await response.json();

      if (!response.ok || data.error) {
        setSubscriptionError(data.error ?? "Feil ved henting av abonnement");
        setErrorTraceId(data.traceId ?? null);
        return;
      }

      if (data.githubAccountLinked === false) {
        setNeedsGitHubLink(true);
        setEligible(data.icanhazcopilot);
        return;
      }

      setSubscriptionError(null);
      setErrorTraceId(null);
      setNeedsGitHubLink(false);
      setEligible(data.icanhazcopilot);
      setCopilotSubscription(data.subscription);
      setGitHubUsername(data.githubUsername);
    } catch (error) {
      console.error("Error fetching subscription details:", error);
      setErrorTraceId(null);
      if (error instanceof Error) {
        setSubscriptionError(error.message);
      } else {
        setSubscriptionError("Ukjent feil ved henting av abonnement");
      }
    } finally {
      setLoading(false);
    }
  };

  const handleClick = async () => {
    if (!eligibility || mutating) return;
    // Never allow mutation when cancellation is pending — the button should be
    // disabled, but guard here as defense-in-depth.
    if (subscription?.pending_cancellation_date) return;

    const action = subscription?.updated_at ? "deactivate" : "activate";
    setMutating(true);
    setMutationError(null);

    try {
      const response = await updateCopilotSubscription(action);
      const data = await response.json();
      if (!response.ok || data.error) {
        setMutationError(data.error ?? `Feil ved ${action === "activate" ? "aktivering" : "deaktivering"} av Copilot`);
      }
    } catch (error) {
      console.error("Error:", error);
      setMutationError("Nettverksfeil. Prøv igjen.");
    } finally {
      await fetchSubscription();
      setMutating(false);
    }
  };

  useEffect(() => {
    let cancelled = false;

    // The budget card does not wait for the subscription lookup.
    async function loadBudget() {
      try {
        const response = await fetch("/api/budget");
        if (response.ok) {
          const budgetData = await response.json();
          if (!cancelled) setBudget(budgetData);
        } else if (response.status === 403 && !cancelled) {
          setBudgetNeedsLink(true);
        }
      } catch {
        // Leave budget as null; the card shows its fallback text.
      } finally {
        if (!cancelled) setBudgetLoading(false);
      }
    }

    async function loadSubscription() {
      let subscriptionResponse: Response | null = null;
      try {
        subscriptionResponse = await fetch("/api/copilot");
      } catch {
        // Handled below as an unknown error.
      }

      if (cancelled) return;

      let resolvedUsername: string | null = null;

      // Handle subscription independently
      if (subscriptionResponse) {
        try {
          const data = await subscriptionResponse.json();
          if (cancelled) return;
          if (data.error) {
            setSubscriptionError(data.error);
            setErrorTraceId(data.traceId ?? null);
          } else if (data.githubAccountLinked === false) {
            setNeedsGitHubLink(true);
            setEligible(data.icanhazcopilot);
          } else {
            setSubscriptionError(null);
            setErrorTraceId(null);
            setNeedsGitHubLink(false);
            setEligible(data.icanhazcopilot);
            setCopilotSubscription(data.subscription);
            setGitHubUsername(data.githubUsername);
            resolvedUsername = data.githubUsername;
          }
        } catch {
          setSubscriptionError("Ukjent feil ved henting av abonnement");
        }
      } else {
        setSubscriptionError("Ukjent feil ved henting av abonnement");
      }

      if (cancelled) return;
      setLoading(false);

      // Fetch usage metrics and daily credits if we have a GitHub username
      if (resolvedUsername) {
        const [usageRes, creditsRes] = await Promise.allSettled([
          fetch(`/api/usage?username=${encodeURIComponent(resolvedUsername)}`),
          fetch(`/api/credits?username=${encodeURIComponent(resolvedUsername)}`),
        ]);
        if (usageRes.status === "fulfilled" && usageRes.value.ok && !cancelled) {
          try {
            setUsageMetrics(await usageRes.value.json());
          } catch {
            /* ignore */
          }
        }
        if (creditsRes.status === "fulfilled" && creditsRes.value.ok && !cancelled) {
          try {
            setDailyCredits(await creditsRes.value.json());
          } catch {
            /* ignore */
          }
        }
      }

      if (!cancelled) setUsageLoading(false);
    }

    loadBudget();
    loadSubscription();
    return () => {
      cancelled = true;
    };
  }, []);

  return (
    <>
      {subscriptionError && (
        <Box paddingBlock="space-8">
          <Alert variant="error">
            {subscriptionError}
            {errorTraceId && (
              <BodyShort size="small" spacing>
                Sporings-ID: <code>{errorTraceId}</code>
              </BodyShort>
            )}
          </Alert>
        </Box>
      )}

      {needsGitHubLink && (
        <Box paddingBlock="space-8">
          <Alert variant="warning">
            <Heading size="small" level="3" spacing>
              GitHub-kontoen din er ikke koblet til Nav
            </Heading>
            <BodyShort spacing>
              For å bruke Copilot må GitHub-kontoen din være koblet til <strong>navikt</strong>-organisasjonen. Logg inn
              via GitHub SSO for å koble kontoen din.
            </BodyShort>
            <Link href="https://github.com/orgs/navikt/sso" target="_blank">
              Koble til GitHub-kontoen via SSO →
            </Link>
          </Alert>
        </Box>
      )}

      <VStack gap="space-16">
        <HGrid columns={{ xs: 1, md: 2, lg: 3 }} gap="space-8">
          <Box padding="space-8" borderRadius="8" className="border min-w-0">
            {" "}
            {loading ? (
              // Five lines and a button, like the loaded card, so the cards below stay put.
              <VStack gap="space-4" role="status">
                <Skeleton variant="text" width="10rem" />
                <Skeleton variant="text" width="8rem" />
                <Skeleton variant="text" width="12rem" />
                <Skeleton variant="text" width="12rem" />
                <Skeleton variant="text" width="10rem" />
                <Skeleton variant="rectangle" width="10rem" height="3rem" />
                <span className="sr-only">Laster abonnement...</span>
              </VStack>
            ) : needsGitHubLink ? (
              <BodyShort>Koble GitHub-kontoen din til navikt-organisasjonen for å aktivere Copilot.</BodyShort>
            ) : subscriptionError ? (
              <BodyShort>Noe gikk galt ved henting av abonnementsinformasjon. Prøv å laste siden på nytt.</BodyShort>
            ) : !eligibility ? (
              <BodyShort>
                Du har ikke tilgang til å få GitHub Copilot nå. GitHub Copilot er bare tilgjengelig for ansatte og
                konsulenter i Utvikling og Data.
              </BodyShort>
            ) : subscription ? (
              <VStack gap="space-4">
                <BodyShort>
                  <strong>Plan:</strong>{" "}
                  {subscription.plan_type
                    ? subscription.plan_type === "business"
                      ? "Bedriftsplan"
                      : "Individuell plan"
                    : "Ikke tilgjengelig"}
                </BodyShort>
                <BodyShort>
                  <strong>Status:</strong>{" "}
                  {subscription.pending_cancellation_date
                    ? "Kansellering pågår"
                    : subscription.updated_at
                      ? "Aktiv"
                      : "Inaktiv"}
                </BodyShort>
                <BodyShort>
                  <strong>Sist oppdatert:</strong>{" "}
                  {subscription.updated_at
                    ? new Date(subscription.updated_at).toLocaleDateString()
                    : "Ikke tilgjengelig"}
                </BodyShort>
                <BodyShort>
                  <strong>Siste aktivitet:</strong>{" "}
                  {subscription.last_activity_at
                    ? new Date(subscription.last_activity_at).toLocaleDateString()
                    : "Ikke tilgjengelig"}
                </BodyShort>
                <BodyShort>
                  <strong>Siste editor:</strong> {subscription.last_activity_editor || "Ikke tilgjengelig"}
                </BodyShort>
                <SubscriptionActionButton subscription={subscription} onClick={handleClick} isLoading={mutating} />
                {mutationError && (
                  <Alert variant="error" size="small">
                    {mutationError}
                  </Alert>
                )}
                {!subscription.pending_cancellation_date && <SeatProfile hasSeat={!!subscription.updated_at} />}
              </VStack>
            ) : (
              <VStack gap="space-4">
                <Heading size="small" level="3">
                  Du har ikke Copilot ennå
                </Heading>
                <BodyShort>
                  Du er kvalifisert for GitHub Copilot. Aktiver for å komme i gang – det er raskt gjort.
                </BodyShort>
                <SubscriptionActionButton subscription={subscription} onClick={handleClick} isLoading={mutating} />
                {mutationError && (
                  <Alert variant="error" size="small">
                    {mutationError}
                  </Alert>
                )}
                <SeatProfile hasSeat={false} />
              </VStack>
            )}
          </Box>
          <Box padding="space-8" borderRadius="8" className="border min-w-0">
            <VStack gap="space-4">
              <Heading size="medium" level="3">
                Brukerinformasjon
              </Heading>
              <BodyShort>
                <strong>Navn:</strong> {user.firstName} {user.lastName}
              </BodyShort>
              <BodyShort className="break-all">
                <strong>E-post:</strong> {user.email}
              </BodyShort>
              <div>
                <strong>GitHub:</strong>
                {githubUsername ? (
                  <span>
                    {" "}
                    <a href={`https://github.com/${githubUsername}`}>{githubUsername}</a>
                  </span>
                ) : loading ? (
                  <span role="status" className="inline-block align-middle" style={{ marginLeft: "var(--ax-space-8)" }}>
                    <Skeleton variant="text" width="8rem" />
                  </span>
                ) : (
                  <span> Ikke koblet</span>
                )}
              </div>
              {showGroups && (
                <div>
                  <strong>Grupper:</strong>
                  <ul className="list-disc list-inside" style={{ marginLeft: "var(--ax-space-16)" }}>
                    {user.groups.map((group, index) => (
                      <li key={index} className="break-all">
                        {group}
                      </li>
                    ))}
                  </ul>
                </div>
              )}
            </VStack>
          </Box>
          <Box padding="space-8" borderRadius="8" className="border min-w-0">
            <VStack gap="space-4">
              <Heading size="medium" level="3">
                AI Credits-grense
              </Heading>
              {budgetLoading ? (
                <VStack gap="space-4" role="status">
                  <Skeleton variant="text" width="100%" />
                  <Skeleton variant="rectangle" height="0.5rem" />
                  <Skeleton variant="text" width="100%" />
                  <Skeleton variant="text" width="100%" />
                  <Skeleton variant="text" width="100%" />
                  <Skeleton variant="text" width="100%" />
                  <Skeleton variant="text" width="70%" />
                  <span className="sr-only">Laster budsjett...</span>
                </VStack>
              ) : budget ? (
                <>
                  {budget.consumedAmount !== null ? (
                    <>
                      <div style={{ width: "100%" }}>
                        <div
                          style={{
                            display: "flex",
                            justifyContent: "space-between",
                            marginBottom: "var(--ax-space-4)",
                          }}
                        >
                          <BodyShort size="small" className="text-gray-600">
                            {budget.isOverride ? "Utvidet grense" : "Grense"} ·{" "}
                            {Math.round((budget.consumedAmount / budget.budgetAmount) * 100)}% brukt
                          </BodyShort>
                          <BodyShort size="small" className="text-gray-600">
                            {formatNumber(budget.consumedAmount)} / {formatNumber(budget.budgetAmount)} USD
                          </BodyShort>
                        </div>
                        <ProgressBar
                          value={budget.consumedAmount}
                          valueMax={budget.budgetAmount}
                          size="small"
                          aria-label={`${Math.round((budget.consumedAmount / budget.budgetAmount) * 100)}% av AI Credits-grensen brukt`}
                        />
                      </div>
                      <BodyShort size="small">
                        Grensen er satt for å unngå uventet høyt forbruk – ikke et mål du skal nå. Ubrukt kapasitet
                        overføres ikke, og Nav betaler bare for faktisk forbruk.
                      </BodyShort>
                    </>
                  ) : (
                    <>
                      {budget.isOverride && (
                        <Tag variant="info" size="small">
                          Utvidet budsjett
                        </Tag>
                      )}
                      <BodyShort>
                        <strong>Månedlig grense:</strong> {formatNumber(budget.budgetAmount)} USD
                      </BodyShort>
                      <BodyShort size="small" className="text-gray-600">
                        {budget.isOverride
                          ? "Ingen forbruksdata for denne grensen."
                          : "GitHub rapporterer ikke individuelt forbruk for standardgrensen."}
                      </BodyShort>
                    </>
                  )}
                  {!budget.isOverride && (
                    <BodyShort size="small">
                      Standardgrense for alle Nav-utviklere. Bruk Copilot normalt. Nav betaler bare for faktisk forbruk,
                      ikke for ubrukt kapasitet.
                    </BodyShort>
                  )}
                </>
              ) : budgetNeedsLink ? (
                <BodyShort>
                  Koble GitHub-kontoen din til Nav-identiteten din for å se budsjettet.{" "}
                  <Link href="https://github.com/orgs/navikt/sso" target="_blank">
                    Koble til GitHub-kontoen via SSO
                  </Link>
                </BodyShort>
              ) : (
                <BodyShort>Ingen budsjettinformasjon tilgjengelig.</BodyShort>
              )}
            </VStack>
          </Box>
        </HGrid>

        {/* Usage row — only shown when we have data or are loading with a GitHub account */}
        {(usageLoading || usageMetrics || githubUsername) && (
          <HGrid columns={{ xs: 1, md: 3 }} gap="space-8">
            {/* Card: Kodeforslag */}
            <Box padding="space-8" borderRadius="8" className="border min-w-0">
              <VStack gap="space-4">
                <VStack gap="space-1">
                  <Heading size="medium" level="3">
                    Kodeforslag (30 dager)
                  </Heading>
                  <Detail className="text-gray-600">
                    Inline kodeforslag i IDE, der Copilot foreslår kode mens du skriver
                  </Detail>
                </VStack>
                {usageLoading ? (
                  <VStack gap="space-4" role="status">
                    <Skeleton variant="text" width="12rem" />
                    <Skeleton variant="rectangle" height="0.5rem" />
                    <Skeleton variant="text" width="10rem" />
                    <Skeleton variant="text" width="8rem" />
                    <span className="sr-only">Laster kodedata...</span>
                  </VStack>
                ) : usageMetrics && usageMetrics.total_generations > 0 ? (
                  <>
                    <div style={{ width: "100%" }}>
                      <div
                        style={{
                          display: "flex",
                          justifyContent: "space-between",
                          marginBottom: "var(--ax-space-4)",
                        }}
                      >
                        <BodyShort size="small" className="text-gray-600">
                          Forslag akseptert
                        </BodyShort>
                        <BodyShort size="small" className="text-gray-600">
                          {usageMetrics.total_acceptances} / {usageMetrics.total_generations} (
                          {Math.round((usageMetrics.total_acceptances / usageMetrics.total_generations) * 100)}%)
                        </BodyShort>
                      </div>
                      <ProgressBar
                        value={usageMetrics.total_acceptances}
                        valueMax={usageMetrics.total_generations}
                        size="small"
                        aria-label={`${Math.round((usageMetrics.total_acceptances / usageMetrics.total_generations) * 100)}% av kodeforslag akseptert`}
                      />
                    </div>
                    <BodyShort>
                      <strong>Linjer akseptert:</strong> {formatNumber(usageMetrics.total_lines_accepted)}
                    </BodyShort>
                    {usageMetrics.days_used_code_review > 0 && (
                      <BodyShort>
                        <strong>Kode-gjennomgang:</strong> {usageMetrics.days_used_code_review} dager{" "}
                        <Detail as="span" className="text-gray-600">
                          (Copilot code review i PR)
                        </Detail>
                      </BodyShort>
                    )}
                  </>
                ) : (
                  <BodyShort>Ingen data for kodeforslag.</BodyShort>
                )}
              </VStack>
            </Box>

            {/* Card: Nav Pilot CLI */}
            <Box padding="space-8" borderRadius="8" className="border min-w-0">
              <VStack gap="space-4">
                <VStack gap="space-1">
                  <Heading size="medium" level="3">
                    Copilot CLI (30 dager)
                  </Heading>
                  <Detail className="text-gray-600">
                    GitHub Copilot i terminal, med chat, agenter og verktøykall via nav-pilot eller gh copilot
                  </Detail>
                </VStack>
                {usageLoading ? (
                  <VStack gap="space-4" role="status">
                    <Skeleton variant="text" width="10rem" />
                    <Skeleton variant="text" width="8rem" />
                    <Skeleton variant="text" width="8rem" />
                    <Skeleton variant="text" width="80%" />
                    <Skeleton variant="text" width="12rem" />
                    <span className="sr-only">Laster CLI-data...</span>
                  </VStack>
                ) : usageMetrics && usageMetrics.days_used_cli > 0 ? (
                  <>
                    <BodyShort>
                      <strong>Aktive dager:</strong> {usageMetrics.days_used_cli} av {usageMetrics.days_in_period}
                    </BodyShort>
                    <BodyShort>
                      <strong>Sesjoner:</strong> {formatNumber(usageMetrics.cli_sessions)}
                    </BodyShort>
                    <BodyShort>
                      <strong>Prompts:</strong> {formatNumber(usageMetrics.cli_prompts)}
                    </BodyShort>
                    <BodyShort>
                      <strong>Verktøykall:</strong> {formatNumber(usageMetrics.cli_total_requests)}{" "}
                      <Detail as="span" className="text-gray-600">
                        (MCP-kall, filoperasjoner, m.m.)
                      </Detail>
                    </BodyShort>
                    {usageMetrics.cli_prompt_tokens > 0 && (
                      <BodyShort size="small" className="text-gray-600">
                        {formatNumber(Math.round(usageMetrics.cli_prompt_tokens / 1_000_000))}M prompt-tokens ·{" "}
                        {formatNumber(Math.round(usageMetrics.cli_output_tokens / 1_000))}K output-tokens
                      </BodyShort>
                    )}
                  </>
                ) : (
                  <BodyShort>Ingen CLI-data tilgjengelig.</BodyShort>
                )}
              </VStack>
            </Box>

            {/* Card: Top models */}
            <Box padding="space-8" borderRadius="8" className="border min-w-0">
              <VStack gap="space-4">
                <VStack gap="space-1">
                  <Heading size="medium" level="3">
                    Modeller brukt (30 dager)
                  </Heading>
                  <Detail className="text-gray-600">
                    KI-modeller rangert etter antall interaksjoner (chat + kodeforslag)
                  </Detail>
                </VStack>
                {usageLoading ? (
                  <VStack gap="space-4" role="status">
                    {/* The API returns up to five models. */}
                    {[0, 1, 2, 3, 4].map((i) => (
                      <div key={i}>
                        <Skeleton variant="text" width="12rem" />
                        <Skeleton variant="rectangle" height="0.5rem" />
                      </div>
                    ))}
                    <span className="sr-only">Laster modelldata...</span>
                  </VStack>
                ) : usageMetrics?.top_models?.length ? (
                  (() => {
                    const maxInteractions = usageMetrics.top_models[0].interactions;
                    return (
                      <VStack gap="space-4">
                        {usageMetrics.top_models.map((m) => (
                          <div key={m.model}>
                            <div
                              style={{
                                display: "flex",
                                justifyContent: "space-between",
                                gap: "var(--ax-space-8)",
                                marginBottom: "var(--ax-space-4)",
                              }}
                            >
                              <BodyShort size="small" className="break-words min-w-0">
                                {m.model}
                              </BodyShort>
                              <BodyShort size="small" className="text-gray-600 shrink-0">
                                {formatNumber(m.interactions)}
                              </BodyShort>
                            </div>
                            <ProgressBar
                              value={m.interactions}
                              valueMax={maxInteractions}
                              size="small"
                              aria-label={`${m.model}: ${m.interactions} interaksjoner`}
                            />
                          </div>
                        ))}
                      </VStack>
                    );
                  })()
                ) : (
                  <BodyShort>Ingen modelldata tilgjengelig.</BodyShort>
                )}
              </VStack>
            </Box>
          </HGrid>
        )}

        {/* Row 3: Daily credit usage chart */}
        {/* Shown while loading too, so the row does not push in once the username is known. */}
        {(usageLoading || (dailyCredits && githubUsername)) && (
          <Box padding="space-8" borderRadius="8" className="border min-w-0">
            <VStack gap="space-4">
              <Heading size="medium" level="3" id="daglig-forbruk" tabIndex={-1}>
                AI Credits-forbruk per dag (30 dager)
              </Heading>
              {usageLoading ? (
                <VStack gap="space-4" role="status">
                  <Skeleton variant="text" width="70%" />
                  <div className={chartBoxClass}>
                    <Skeleton variant="rectangle" height="100%" />
                  </div>
                  <span className="sr-only">Laster kredittdata...</span>
                </VStack>
              ) : dailyCredits ? (
                <DailyCreditsChart data={dailyCredits} />
              ) : null}
            </VStack>
          </Box>
        )}
      </VStack>
    </>
  );
};

export default SubscriptionDetails;
