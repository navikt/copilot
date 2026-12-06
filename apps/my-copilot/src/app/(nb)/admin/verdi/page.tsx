import type { Metadata } from "next";
import { cache } from "react";
import { BodyLong, BodyShort, Heading, HelpText, HStack, VStack } from "@navikt/ds-react";
import { MissingDataAlert, MissingDataNote } from "@/components/admin/missing-data-alert";
import { StatCard } from "@/components/admin/stat-card";
import { StatStrip } from "@/components/admin/stat-strip";
import { InsightPage, InsightSection } from "@/components/insight-page";
import { PlainTable } from "@/components/charts/chart-figure";
import ErrorState from "@/components/error-state";
import { getUserToken, requireAdmin } from "@/lib/auth";
import {
  getAdminMonthlyOverview,
  getAdminVolume,
  getAdoptionData,
  getBillingModelBreakdown,
  getCopilotPRsMonthly,
  getCopilotUsageMetrics,
  getNavPilotTelemetry,
  getRepositoryUsage,
  getTeamGrossOverview,
  getTeamNetOverview,
} from "@/lib/cached-bigquery";
import { formatDate, formatMinutes, formatNumber, formatPercent, formatUSD } from "@/lib/format";
import { teamInsightMonth } from "@/lib/month-utils";
import { monthName } from "@/lib/team-year";
import type { NavPilotClientTokens, RepoVelocityCohort } from "@/lib/types";
import { buildVerdiMonths, buildVerdiRepos, buildVerdiTeams } from "@/lib/verdi";

export const metadata: Metadata = {
  title: "Verdi og effekt",
  description: "Kostnad per resultat, kodeagent, kodegjennomgang, kontekstforbruk og fordeling per team og repo.",
  robots: { index: false, follow: false },
};

const loadVerdiData = cache(async (token: string) => {
  const year = new Date().getUTCFullYear();
  const teamMonth = teamInsightMonth(undefined);
  const [
    admin,
    breakdownRes,
    usageRes,
    copilotPRsRes,
    volume,
    reposRes,
    teamGross,
    teamNet,
    adoptionRes,
    telemetryRes,
  ] = await Promise.all([
    getAdminMonthlyOverview(year, token).catch(() => undefined),
    getBillingModelBreakdown(token, 12).catch(() => undefined),
    getCopilotUsageMetrics(token).catch(() => undefined),
    getCopilotPRsMonthly(token).catch(() => undefined),
    getAdminVolume(year, token).catch(() => undefined),
    getRepositoryUsage(token).catch(() => undefined),
    getTeamGrossOverview(teamMonth, token).catch(() => undefined),
    getTeamNetOverview(teamMonth, token).catch(() => undefined),
    getAdoptionData(token).catch(() => undefined),
    getNavPilotTelemetry(token).catch(() => undefined),
  ]);

  const missing = {
    monthly: admin === undefined ? "månedlige kostnadstall" : null,
    breakdown: !breakdownRes || breakdownRes.error != null ? "modellkostnader" : null,
    usage: !usageRes || usageRes.error != null ? "PR-tall for hele virksomheten" : null,
    copilotPRs: !copilotPRsRes || copilotPRsRes.error != null ? "månedlige PR-tall fra repoene" : null,
    volume: volume === undefined ? "tokenforbruk" : null,
    repos: !reposRes || reposRes.error != null ? "repodata" : null,
    teamGross: teamGross === undefined ? "brutto teamkostnader" : null,
    teamNet: teamNet === undefined ? "netto teamkostnader" : null,
    adoption: !adoptionRes || adoptionRes.error != null ? "tall for KI-tilpasninger og PR-aktivitet per team" : null,
    telemetry: !telemetryRes || telemetryRes.error != null ? "sesjonstelemetri fra nav-pilot" : null,
  };
  const usage = missing.usage ? null : (usageRes?.usage ?? null);
  const months = buildVerdiMonths({
    admin: admin ?? null,
    breakdown: missing.breakdown ? null : (breakdownRes?.breakdown ?? null),
    usage,
    copilotPRs: missing.copilotPRs ? null : (copilotPRsRes?.months ?? null),
    volume: volume ?? [],
  });
  const repos = buildVerdiRepos(missing.repos ? [] : (reposRes?.repositories ?? []));
  const adoption = missing.adoption ? null : adoptionRes?.data;
  const teams = buildVerdiTeams(teamNet ?? null, teamGross ?? null, adoption?.teams);
  const adoptionSummary = adoption?.summary ?? null;
  const telemetry = missing.telemetry ? null : (telemetryRes?.telemetry ?? null);
  const updated =
    usage?.at(-1)?.day ?? telemetry?.latest_day ?? admin?.coverage.last_gross_day ?? teamGross?.last_usage_day ?? null;

  return { months, repos, teams, adoptionSummary, telemetry, updated, missing };
});

const dash = "–";
const fmtUsd = (v: number | null) => (v !== null ? formatUSD(v) : dash);
const fmtPct = (v: number | null) => (v !== null ? formatPercent(v, 1) : dash);
const fmtRatio = (v: number | null) => (v !== null ? `${formatNumber(v)}:1` : dash);
const mLabel = (m: string, preliminary: boolean) => `${monthName(m)}${preliminary ? " (foreløpig)" : ""}`;

function VerdiStatCard({
  value,
  label,
  helpText,
  helpTitle,
  subtitle,
}: {
  value: string;
  label: string;
  helpText: string;
  helpTitle: string;
  subtitle: string;
}) {
  return (
    <StatCard title={label}>
      <VStack gap="space-4">
        <HStack align="center" gap="space-4">
          <Heading as="p" size={value.length > 6 ? "medium" : "xlarge"} style={{ overflowWrap: "anywhere" }}>
            {value}
          </Heading>
          <HelpText title={helpTitle}>{helpText}</HelpText>
        </HStack>
        <BodyShort size="small" textColor="subtle">
          {subtitle}
        </BodyShort>
      </VStack>
    </StatCard>
  );
}

function velocityCohortRow(label: string, c?: RepoVelocityCohort | null): string[] | null {
  if (!c || c.active_pr_repos_30d === 0) return null;
  const prsPerRepo = Math.round((c.prs_merged_30d / c.active_pr_repos_30d) * 10) / 10;
  return [
    label,
    formatNumber(c.active_pr_repos_30d),
    formatNumber(c.prs_merged_30d),
    formatNumber(prsPerRepo),
    formatNumber(c.prs_created_by_copilot_30d),
    formatNumber(c.prs_reviewed_by_copilot_30d),
    formatMinutes(c.avg_median_minutes_to_merge_30d != null ? Math.round(c.avg_median_minutes_to_merge_30d) : null),
  ];
}

function clientTokenRow(label: string, t?: NavPilotClientTokens): string[] | null {
  if (!t) return null;
  const totalIn = t.cache_read_tokens + t.cache_write_tokens + t.input_tokens;
  if (totalIn === 0 && t.output_tokens === 0) return null;
  const cachePct = totalIn > 0 ? (t.cache_read_tokens / totalIn) * 100 : null;
  const uncachedRatio = t.output_tokens > 0 ? Math.round((t.input_tokens / t.output_tokens) * 10) / 10 : null;
  return [
    label,
    formatNumber(t.cache_read_tokens),
    formatNumber(t.cache_write_tokens),
    formatNumber(t.input_tokens),
    formatNumber(t.output_tokens),
    fmtPct(cachePct),
    fmtRatio(uncachedRatio),
  ];
}

export default async function AdminVerdiPage() {
  await requireAdmin();
  const token = await getUserToken();
  if (!token) return <ErrorState title="Verdi og effekt" message="Mangler innloggingstoken" />;

  const { months, repos, teams, adoptionSummary, telemetry, updated, missing } = await loadVerdiData(token);
  const prMonths = months.filter((m) => m.prTotalCreated > 0 || m.prReviewedByCopilot > 0);
  const reviewSources = [
    missing.monthly,
    missing.breakdown,
    missing.usage,
    prMonths.length === 0 ? missing.copilotPRs : null,
  ].filter((source) => source !== null);
  const agentSources = [...reviewSources, missing.volume].filter((source) => source !== null);
  const latestPR = prMonths.at(-1) ?? null;
  const tokenMonths = months.filter((m) => m.cliInputTokens > 0 || m.appInputTokens > 0);
  const latestToken = tokenMonths.at(-1) ?? null;
  const sessionTokenRows = [
    clientTokenRow("Copilot CLI (nav-pilot)", telemetry?.copilot_tokens_7d),
    clientTokenRow("OpenCode (nav-pilot)", telemetry?.opencode_tokens_7d),
  ].filter((r): r is string[] => r !== null);
  const velocityCohortRows = [
    velocityCohortRow("Med KI-tilpasninger", adoptionSummary?.velocity_customized),
    velocityCohortRow("Uten KI-tilpasninger", adoptionSummary?.velocity_uncustomized),
  ].filter((r): r is string[] => r !== null);
  const hasGuardrails =
    (telemetry?.hook_runs_7d ?? 0) > 0 ||
    (telemetry?.hook_action_flagged_7d ?? 0) > 0 ||
    (telemetry?.hook_redactions_7d ?? 0) > 0 ||
    (telemetry?.hook_loop_guards_7d ?? 0) > 0 ||
    (telemetry?.sync_updates_7d ?? 0) > 0 ||
    (telemetry?.sync_conflicts_7d ?? 0) > 0 ||
    (telemetry?.launch_errors_7d ?? 0) > 0;

  return (
    <InsightPage
      title="Verdi og effekt"
      description="Kostnad per resultat, kodeagent, kodegjennomgang, kontekstforhold og fordeling per team og repo."
      collapseSource
      source={
        <VStack gap="space-12">
          <BodyLong>
            Kostnadstallene kommer fra <code>/admin/billing/monthly</code>, <code>/admin/billing/volume</code> og{" "}
            <code>/billing/model-breakdown</code> (netto USD etter rabatt, uten lisenser). Pull request-tallene kommer
            fra <code>/usage/metrics</code> (GitHubs <code>pull_requests</code>-felt fra 17. juli 2026),{" "}
            <code>/usage/copilot-prs</code> og <code>/usage/repositories</code> (<code>v_repository_usage</code>,
            offentlige og interne repoer med minst fem PR-er). Tokentallene kommer fra{" "}
            <code>/admin/billing/volume</code> og <code>/mimir/telemetry</code> (<code>mimir_daily</code>). Teamkostnad
            og tilpasninger kommer fra <code>/usage/team-net</code>, <code>/usage/team-gross</code> og{" "}
            <code>/adoption/teams</code> med femgrense.
          </BodyLong>
          <MethodNotes />
        </VStack>
      }
    >
      <InsightSection id="kort-fortalt" title="Kort fortalt">
        <BodyLong>
          Kostnadssiden viser hva Copilot koster. Her ser du hva vi får igjen i pull requests, kodegjennomgang og
          tokenforbruk, basert på tallene vi allerede samler inn. Grupper med færre enn fem aktive brukere eller færre
          enn fem pull requests vises ikke enkeltvis.
        </BodyLong>
        <BodyShort size="small" textColor="subtle">
          Sist oppdatert: {updated ? formatDate(updated) : "kunne ikke hentes"}.
        </BodyShort>
      </InsightSection>
      <MissingDataAlert sources={Object.values(missing).filter((source) => source !== null)} />
      <InsightSection id="kostnad-per-resultat" title="Kostnad per resultat">
        <BodyShort size="small" textColor="subtle">
          Fakturadata skiller ut varelinjene for kodeagenten (<code>Copilot Cloud Agent</code>) og automatisk
          kodegjennomgang (<code>code-review-model</code>), mens IDE-chat og CLI deler de øvrige modell-SKU-ene. Her
          vises kodeagentkostnad per merget agent-PR og total netto kostnad delt på alle mergede pull requests.
        </BodyShort>
        {agentSources.length > 0 ? (
          <MissingDataNote message="Kunne ikke hente kostnad per resultat." />
        ) : latestPR ? (
          <StatStrip>
            <VerdiStatCard
              value={fmtUsd(latestPR.usdPerMergedPR)}
              label="USD per merget PR (total)"
              subtitle={mLabel(latestPR.month, latestPR.preliminary)}
              helpTitle="Total kostnad per merget PR"
              helpText="Månedens totale netto kostnad delt på alle mergede pull requests i måneden."
            />
            <VerdiStatCard
              value={fmtUsd(latestPR.usdPerAgentMergedPRDirect ?? latestPR.usdPerAgentMergedPR)}
              label={
                latestPR.usdPerAgentMergedPRDirect !== null
                  ? "USD per merget agent-PR (SKU)"
                  : "USD per merget agent-PR (grovt)"
              }
              subtitle={mLabel(latestPR.month, latestPR.preliminary)}
              helpTitle="Kostnad per merget kodeagent-PR"
              helpText="Månedens netto kostnad for Copilot Cloud Agent delt på pull requests opprettet av kodeagenten som ble merget."
            />
          </StatStrip>
        ) : (
          <BodyShort>Ingen månedlige PR- og kostnadstall ennå.</BodyShort>
        )}
        {agentSources.length === 0 && prMonths.length > 0 && (
          <PlainTable
            scrollLabel="Kostnad per resultat per måned"
            rows={[
              [
                "Måned",
                "Netto kostnad",
                "Mergede PR-er",
                "USD / PR (total)",
                "USD / agent-PR (SKU)",
                "USD / agent-PR (grovt)",
              ],
              ...prMonths.map((m) => [
                mLabel(m.month, m.preliminary),
                fmtUsd(m.netUsd),
                formatNumber(m.prTotalMerged),
                fmtUsd(m.usdPerMergedPR),
                fmtUsd(m.usdPerAgentMergedPRDirect),
                fmtUsd(m.usdPerAgentMergedPR),
              ]),
            ]}
          />
        )}
      </InsightSection>

      <InsightSection id="kodeagent" title="Kodeagentens effekt">
        <BodyShort size="small" textColor="subtle">
          Hvor mange pull requests Copilot coding agent oppretter, forholdet mellom mergede og opprettede PR-er i
          måneden, median tid til merge og direkte SKU-kostnad per merget agent-PR. Siden PR-er kan opprettes i én måned
          og merges i en senere måned, kan forholdstallet overstige 100 %. Kjøringer som avbrytes uten at det opprettes
          en PR, koster fortsatt kreditter, så kostnad per merget PR fanger opp både vellykkede og avbrutte kjøringer.
        </BodyShort>
        {agentSources.length > 0 ? (
          <MissingDataNote message="Kunne ikke hente tall for kodeagenten." />
        ) : latestPR ? (
          <StatStrip>
            <VerdiStatCard
              value={formatNumber(latestPR.prCreatedByCopilot)}
              label="PR-er opprettet av agent"
              subtitle={mLabel(latestPR.month, latestPR.preliminary)}
              helpTitle="PR-er opprettet av agent"
              helpText="Pull requests som Copilot coding agent har opprettet i løpet av måneden."
            />
            <VerdiStatCard
              value={fmtPct(latestPR.agentMergeSharePct)}
              label="Mergede mot opprettede"
              subtitle={`${formatNumber(latestPR.prMergedCopilotAuthored)} merget i måneden`}
              helpTitle="Mergede mot opprettede (flytrate)"
              helpText="Agent-PR-er merget i måneden delt på agent-PR-er opprettet i samme måned. Kan overstige 100 % når PR-er fra tidligere måneder merges."
            />
            <VerdiStatCard
              value={formatMinutes(latestPR.avgMedianMinutesToMergeCopilot)}
              label="Tid til merge (agent)"
              subtitle={`Alle PR-er: ${formatMinutes(latestPR.avgMedianMinutesToMerge)}`}
              helpTitle="Tid til merge (agent)"
              helpText="PR-vektet gjennomsnitt av daglig mediantid fra opprettelse til merge for agent-PR-er."
            />
            <VerdiStatCard
              value={fmtUsd(latestPR.usdPerAgentMergedPRDirect ?? latestPR.usdPerAgentMergedPR)}
              label={
                latestPR.usdPerAgentMergedPRDirect !== null
                  ? "USD per merget agent-PR (SKU)"
                  : "USD per merget agent-PR (grovt)"
              }
              subtitle={
                latestPR.cloudAgentNetUsd !== null
                  ? `SKU-kostnad: ${fmtUsd(latestPR.cloudAgentNetUsd)}`
                  : "Hele månedskostnaden delt på agent-PR"
              }
              helpTitle="USD per merget agent-PR"
              helpText="Månedens nettobeløp for Copilot Cloud Agent delt på antall mergede agent-PR-er."
            />
          </StatStrip>
        ) : (
          <BodyShort>Ingen data om kodeagenten ennå.</BodyShort>
        )}
        {agentSources.length === 0 && prMonths.length > 0 && (
          <PlainTable
            scrollLabel="Kodeagentens effekt per måned"
            rows={[
              [
                "Måned",
                "Opprettet av agent",
                "Merget",
                "Mergede / opprettede",
                "Tid til merge (agent)",
                "Tid til merge (alle)",
                "Agentkostnad (SKU)",
                "USD / merget agent-PR",
              ],
              ...prMonths.map((m) => [
                mLabel(m.month, m.preliminary),
                formatNumber(m.prCreatedByCopilot),
                formatNumber(m.prMergedCopilotAuthored),
                fmtPct(m.agentMergeSharePct),
                formatMinutes(m.avgMedianMinutesToMergeCopilot),
                formatMinutes(m.avgMedianMinutesToMerge),
                fmtUsd(m.cloudAgentNetUsd),
                fmtUsd(m.usdPerAgentMergedPRDirect ?? m.usdPerAgentMergedPR),
              ]),
            ]}
          />
        )}
      </InsightSection>

      <InsightSection id="kodegjennomgang" title="Verdi av kodegjennomgang">
        <BodyShort size="small" textColor="subtle">
          Aktivitet i kodegjennomgang og fakturert modellkostnad vises hver for seg. Kostnad og aktivitet kan ikke
          kobles til de samme gjennomgangene, så vi beregner ikke kostnad per gjennomgang eller forslag tatt i bruk.
        </BodyShort>
        {reviewSources.length > 0 ? (
          <MissingDataNote message="Kunne ikke hente tall for kodegjennomgang." />
        ) : latestPR ? (
          <StatStrip>
            <VerdiStatCard
              value={formatNumber(latestPR.prReviewedByCopilot)}
              label="PR-er gjennomgått av Copilot"
              subtitle={mLabel(latestPR.month, latestPR.preliminary)}
              helpTitle="PR-er gjennomgått av Copilot"
              helpText="Pull requests som har fått minst én kodegjennomgang fra Copilot i løpet av måneden."
            />
            <VerdiStatCard
              value={fmtPct(latestPR.reviewAppliedSharePct)}
              label="Forslag tatt i bruk"
              subtitle={`${formatNumber(latestPR.copilotAppliedSuggestions)} av ${formatNumber(latestPR.copilotSuggestions)} forslag`}
              helpTitle="Forslag tatt i bruk"
              helpText="Andel av Copilots endringsforslag i kodegjennomgang som utvikleren har tatt direkte i bruk."
            />
            <VerdiStatCard
              value={fmtUsd(latestPR.codeReviewNetUsd)}
              label="Modellkostnad kodegjennomgang"
              subtitle={
                latestPR.codeReviewSharePct !== null
                  ? `${formatPercent(latestPR.codeReviewSharePct, 1)} av månedskostnaden`
                  : mLabel(latestPR.month, latestPR.preliminary)
              }
              helpTitle="Modellkostnad kodegjennomgang"
              helpText="Fakturert nettobeløp for modellfamilien som brukes til kodegjennomgang i GitHub."
            />
          </StatStrip>
        ) : (
          <BodyShort>Ingen data om kodegjennomgang ennå.</BodyShort>
        )}
        {reviewSources.length === 0 && prMonths.length > 0 && (
          <PlainTable
            scrollLabel="Kodegjennomgang per måned"
            rows={[
              [
                "Måned",
                "Gjennomgått",
                "Merget",
                "Forslag",
                "Tatt i bruk",
                "Andel tatt i bruk",
                "Tid til merge (gjennomgått)",
                "Modellkostnad",
              ],
              ...prMonths.map((m) => [
                mLabel(m.month, m.preliminary),
                formatNumber(m.prReviewedByCopilot),
                formatNumber(m.prMergedCopilotReviewed),
                formatNumber(m.copilotSuggestions),
                formatNumber(m.copilotAppliedSuggestions),
                fmtPct(m.reviewAppliedSharePct),
                formatMinutes(m.avgMedianMinutesToMergeReviewed),
                fmtUsd(m.codeReviewNetUsd),
              ]),
            ]}
          />
        )}
      </InsightSection>

      <InsightSection id="kontekst" title="Kontekstforhold (inndata mot utdata)">
        <BodyShort size="small" textColor="subtle">
          GitHub skiller ikke ut hurtigbufrede tokener i <code>usage_metrics</code>, og rapporterer bare tokener for
          Copilot CLI og Copilot-appen. Sesjonstelemetri fra <code>nav-pilot</code> (siste syv dager) viser derimot hvor
          stor andel av inndata som leses fra hurtigbuffer (<code>cache_read</code>) mot fersk inndata (
          <code>input</code>).
        </BodyShort>
        {(missing.volume || missing.telemetry) && <MissingDataNote message="Kunne ikke hente alle tokentallene." />}
        {missing.volume ? null : latestToken ? (
          <StatStrip>
            <VerdiStatCard
              value={fmtRatio(latestToken.cliRatio)}
              label="Forhold inn:ut i CLI"
              subtitle={mLabel(latestToken.month, latestToken.preliminary)}
              helpTitle="Forhold inn:ut i CLI"
              helpText="Antall input-tokens sendt per output-token generert i Copilot CLI."
            />
            <VerdiStatCard
              value={formatNumber(latestToken.cliInputTokens)}
              label="Input-tokens i CLI"
              subtitle={`Utdata: ${formatNumber(latestToken.cliOutputTokens)}`}
              helpTitle="Input-tokens i CLI"
              helpText="Samlet antall input-tokens (kontekst og prompt) i Copilot CLI denne måneden."
            />
            <VerdiStatCard
              value={fmtRatio(latestToken.appRatio)}
              label="Forhold inn:ut i Copilot-appen"
              subtitle={mLabel(latestToken.month, latestToken.preliminary)}
              helpTitle="Forhold inn:ut i Copilot-appen"
              helpText="Antall input-tokens sendt per output-token generert i Copilot-appen."
            />
            <VerdiStatCard
              value={formatNumber(latestToken.appInputTokens)}
              label="Input-tokens i Copilot-appen"
              subtitle={`Utdata: ${formatNumber(latestToken.appOutputTokens)}`}
              helpTitle="Input-tokens i Copilot-appen"
              helpText="Samlet antall input-tokens i Copilot-appen denne måneden."
            />
          </StatStrip>
        ) : (
          <BodyShort>Ingen tokentall ennå.</BodyShort>
        )}
        {sessionTokenRows.length > 0 && (
          <>
            <BodyShort size="small" textColor="subtle">
              Hurtigbuffer og fersk inndata siste syv dager fra <code>nav-pilot</code>-sesjoner (minst fem enheter):
            </BodyShort>
            <PlainTable
              scrollLabel="Hurtigbuffer og inndata per klient"
              rows={[
                [
                  "Klient (siste 7 dager)",
                  "Hurtigbuffer lest",
                  "Hurtigbuffer skrevet",
                  "Fersk inndata",
                  "Utdata",
                  "Hurtigbufferandel",
                  "Fersk inn:ut",
                ],
                ...sessionTokenRows,
              ]}
            />
          </>
        )}
        {!missing.volume && tokenMonths.length > 0 && (
          <PlainTable
            scrollLabel="Tokens per måned"
            rows={[
              ["Måned", "CLI inn", "CLI ut", "CLI inn:ut", "App inn", "App ut", "App inn:ut"],
              ...tokenMonths.map((m) => [
                mLabel(m.month, m.preliminary),
                formatNumber(m.cliInputTokens),
                formatNumber(m.cliOutputTokens),
                fmtRatio(m.cliRatio),
                formatNumber(m.appInputTokens),
                formatNumber(m.appOutputTokens),
                fmtRatio(m.appRatio),
              ]),
            ]}
          />
        )}
      </InsightSection>

      <InsightSection id="team-og-repo" title="Kostnad og resultat per team og repo">
        <VStack gap="space-16">
          <BodyShort size="small" textColor="subtle">
            Fakturadata har ikke repo, så oversikten kobler kostnad og tilpasningsgrad per team (minst fem aktive
            brukere) med PR-resultater per repo (offentlige og interne repoer med minst fem PR-er).
          </BodyShort>
          {(missing.teamNet || missing.teamGross || missing.adoption || missing.repos) && (
            <MissingDataNote message="Kunne ikke hente alle tallene for team og repo." />
          )}
          {velocityCohortRows.length > 0 && (
            <>
              <BodyShort size="small">
                PR-gjennomstrømning siste 30 dager for offentlige og interne repoer med og uten KI-tilpasninger:
              </BodyShort>
              <PlainTable
                scrollLabel="PR-gjennomstrømning per repogruppe"
                rows={[
                  [
                    "Repogruppe (siste 30 dager)",
                    "Repoer med PR-er",
                    "Mergede PR-er",
                    "Mergede / repo",
                    "Opprettet av agent",
                    "Gjennomgått av Copilot",
                    "Tid til merge",
                  ],
                  ...velocityCohortRows,
                ]}
              />
            </>
          )}
          {teams && teams.teams.length > 0 ? (
            <>
              <BodyShort size="small">
                Teamkostnad og repotilpasning i {monthName(teams.month)} (
                {teams.basis === "net" ? "fakturert netto" : "brutto anslag"}), samt PR-aktivitet siste 30 dager (minst
                fem mergede PR-er).
              </BodyShort>
              <PlainTable
                scrollLabel="Kostnad og aktivitet per team"
                rows={[
                  [
                    "Team",
                    "Aktive brukere",
                    "Kostnad",
                    "Kostnad per bruker",
                    "Aktive repoer",
                    "Repoer med tilpasninger",
                    "Mergede PR-er (30 d)",
                    "Gjennomgått av Copilot (30 d)",
                    "Tid til merge (30 d)",
                  ],
                  ...teams.teams
                    .slice(0, 20)
                    .map((t) => [
                      t.team_slug,
                      formatNumber(t.users),
                      formatUSD(t.amount_usd),
                      formatUSD(t.per_user_usd),
                      t.activeRepos !== null ? formatNumber(t.activeRepos) : dash,
                      t.reposWithCustomizations !== null && t.adoptionPct !== null
                        ? `${formatNumber(t.reposWithCustomizations)} (${formatPercent(t.adoptionPct, 0)})`
                        : dash,
                      t.prsMerged30d !== null ? formatNumber(t.prsMerged30d) : dash,
                      t.prsReviewedByCopilot30d !== null ? formatNumber(t.prsReviewedByCopilot30d) : dash,
                      formatMinutes(t.avgMedianMinutesToMerge30d),
                    ]),
                  ...(teams.smallTeams > 0
                    ? [
                        [
                          "Andre team (< 5 aktive brukere)",
                          `${formatNumber(teams.smallTeams)} team`,
                          "Skjult (< 5)",
                          dash,
                          dash,
                          dash,
                          dash,
                          dash,
                          dash,
                        ],
                      ]
                    : []),
                ]}
              />
            </>
          ) : !missing.teamNet && !missing.teamGross ? (
            <BodyShort>Ingen teamkostnad tilgjengelig ennå.</BodyShort>
          ) : null}
          {missing.repos ? null : repos.length > 0 ? (
            <>
              <BodyShort size="small">
                Repoer med flest mergede pull requests der Copilot har bidratt som forfatter eller kontrollør (minst fem
                PR-er totalt i repoet).
              </BodyShort>
              <PlainTable
                scrollLabel="PR-er per repo"
                rows={[
                  [
                    "Repo",
                    "PR-er merget",
                    "Skrevet av agent (merget)",
                    "Gjennomgått av Copilot (merget)",
                    "Forslag tatt i bruk",
                    "Tid til merge (agent)",
                    "Tid til merge (alle)",
                  ],
                  ...repos
                    .slice(0, 20)
                    .map((r) => [
                      r.repoName,
                      formatNumber(r.totalMerged),
                      formatNumber(r.mergedCopilotAuthored),
                      formatNumber(r.mergedCopilotReviewed),
                      fmtPct(r.suggestionApplyPct),
                      formatMinutes(r.avgMedianMinutesToMergeCopilot),
                      formatMinutes(r.avgMedianMinutesToMerge),
                    ]),
                ]}
              />
            </>
          ) : (
            <BodyShort>Ingen repodata tilgjengelig ennå.</BodyShort>
          )}
        </VStack>
      </InsightSection>

      {missing.telemetry ? (
        <InsightSection id="nav-pilot-drift" title="Sikkerhetskontroller og synkronisering i nav-pilot (siste 7 dager)">
          <MissingDataNote message="Kunne ikke hente tall fra nav-pilot." />
        </InsightSection>
      ) : hasGuardrails && telemetry ? (
        <InsightSection id="nav-pilot-drift" title="Sikkerhetskontroller og synkronisering i nav-pilot (siste 7 dager)">
          <BodyShort size="small" textColor="subtle">
            Telleverk fra avsluttede <code>nav-pilot</code>-sesjoner og synkronisering siste syv dager (rapporteres bare
            når minst fem enheter bidrar).
          </BodyShort>
          <StatStrip>
            <VerdiStatCard
              value={formatNumber(telemetry.hook_runs_7d ?? 0)}
              label="Sikkerhetssjekker i sesjon"
              subtitle={`${formatNumber(telemetry.hook_action_flagged_7d ?? 0)} handlinger flagget`}
              helpTitle="Sikkerhetssjekker i sesjon"
              helpText="Antall ganger nav-pilots innebygde sikkerhetskontroller (hooks) kjørte under sesjoner siste syv dager."
            />
            <VerdiStatCard
              value={formatNumber(telemetry.hook_redactions_7d ?? 0)}
              label="Sladdede verdier"
              subtitle={`Hemmeligheter: ${formatNumber(telemetry.hook_redact_secrets_7d ?? 0)}, fødselsnr.: ${formatNumber(telemetry.hook_redact_fnr_7d ?? 0)}`}
              helpTitle="Sladdede verdier"
              helpText="Antall ganger nav-pilot sladdet hemmeligheter eller fødselsnumre fra verktøyutdata før de ble sendt til modellen."
            />
            <VerdiStatCard
              value={formatNumber(telemetry.hook_loop_guards_7d ?? 0)}
              label="Gjentakelsesvern utløst"
              subtitle="Avbrutte verktøyløkker"
              helpTitle="Gjentakelsesvern utløst"
              helpText="Antall ganger gjentakelsesvernet (loop guard) stoppet gjentatte identiske verktøykall i en sesjon."
            />
            <VerdiStatCard
              value={formatNumber(telemetry.sync_updates_7d ?? 0)}
              label="Oppdagede synk-oppdateringer"
              subtitle={`${formatNumber(telemetry.sync_conflicts_7d ?? 0)} planlagte erstatninger ved lokale endringer, ${formatNumber(telemetry.launch_errors_7d ?? 0)} oppstartsfeil`}
              helpTitle="Oppdagede synk-oppdateringer"
              helpText="Antall oppdagede oppdateringer i nav-pilot sync siste syv dager (inkludert dry-run), samt antall planlagte erstatninger der lokale endringer lå i veien."
            />
          </StatStrip>
        </InsightSection>
      ) : null}
    </InsightPage>
  );
}

function MethodNotes() {
  return (
    <VStack gap="space-12">
      <BodyShort size="small">
        <strong>Arbeid utenfor pull requests:</strong> Feilsøking, kodeforståelse, oppslag og utforskning i IDE og
        terminal ender ikke nødvendigvis i en pull request eller et akseptert endringsforslag. Lav PR-telling betyr
        derfor ikke nødvendigvis lav nytte.
      </BodyShort>
      <BodyShort size="small">
        <strong>Delte modell-SKU-er for IDE og CLI:</strong> GitHub skiller ut <code>Copilot Cloud Agent</code> og{" "}
        <code>code-review-model</code> som egne varelinjer, men bruker ellers samme modellnavn på tvers av IDE-chat og
        CLI. Direkte kostnad per funksjon finnes derfor for kodeagenten og kodegjennomgang, men ikke for IDE og CLI hver
        for seg.
      </BodyShort>
      <BodyShort size="small">
        <strong>Kostnad og aktivitet i kodegjennomgang:</strong> Modellkostnaden for kodegjennomgang kan ikke kobles til
        de samme gjennomgangene og forslagene som PR-aktiviteten. Derfor vises separate totaler, ikke kostnad per
        gjennomgang eller forslag.
      </BodyShort>
      <BodyShort size="small">
        <strong>Seleksjonsskjevhet i tid til merge:</strong> Kodeagenten settes oftest på små, avgrensede oppgaver, og
        PR-er som lukkes uten merge inngår ikke i mediantiden. Kortere tid til merge for agent-PR-er enn for alle PR-er
        kan derfor skyldes oppgavestørrelse like mye som verktøyet.
      </BodyShort>
      <BodyShort size="small">
        <strong>Goodharts lov:</strong> Tall som kostnad per PR, forslag tatt i bruk og tid til merge er signaler for
        feilsøking og prioritering, ikke måltall det skal styres etter. Hvis målet blir mange eller billige PR-er,
        endres praksisen rundt PR-størrelse uten at den faktiske verdien øker.
      </BodyShort>
    </VStack>
  );
}
