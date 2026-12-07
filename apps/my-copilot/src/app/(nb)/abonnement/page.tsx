import { Suspense } from "react";
import SubscriptionDetails from "@/components/subscription";
import UsageDistributionChart from "@/components/charts/UsageDistributionChart";
import { getUser, getUserToken } from "@/lib/auth";
import { getUsageDistribution, getUserDailyCredits } from "@/lib/cached-bigquery";
import { backendRequest } from "@/lib/backend-api";
import type { Budget } from "@/lib/budget-raise";
import { PageHero } from "@/components/page-hero";
import { Box, Skeleton, VStack } from "@navikt/ds-react";
import { LinkableHeading } from "@/components/linkable-heading";

const osloMonth = new Intl.DateTimeFormat("sv-SE", { timeZone: "Europe/Oslo", year: "numeric", month: "2-digit" });

export default async function AbonnementPage() {
  const user = await getUser();

  return (
    <main id="hovedinnhold" tabIndex={-1}>
      <PageHero title="Abonnement" description="Administrer ditt GitHub Copilot-abonnement." />
      <div className="max-w-7xl mx-auto">
        <Box
          paddingBlock={{ xs: "space-16", sm: "space-20", md: "space-24" }}
          paddingInline={{ xs: "space-16", sm: "space-20", md: "space-32", lg: "space-40" }}
        >
          <VStack gap="space-24">
            <SubscriptionDetails user={user!} />
            <Suspense
              fallback={
                // Same outline as the chart below (heading, intro text, h-64 canvas), so nothing moves when it arrives.
                <VStack gap="space-8">
                  <Skeleton variant="text" width="12rem" />
                  <div>
                    <Skeleton variant="text" width="16rem" />
                    <Skeleton variant="text" width="100%" />
                    <Skeleton variant="text" width="60%" className="mb-8" />
                    <Skeleton variant="rectangle" height="16rem" />
                  </div>
                </VStack>
              }
            >
              <UserDistribution email={user?.email} />
            </Suspense>
          </VStack>
        </Box>
      </div>
    </main>
  );
}

/** Server component: fetches org distribution + user's credits to show placement */
async function UserDistribution({ email }: { email?: string | null }) {
  const token = await getUserToken();
  if (!token || !email) return null;

  // Resolve GitHub username via SAML
  let ghUsername: string | null = null;
  if (process.env.NODE_ENV === "development" && process.env.DEV_GITHUB_LOGIN) {
    ghUsername = process.env.DEV_GITHUB_LOGIN;
  } else {
    try {
      const saml = await backendRequest<{ identity: string; username: string | null }>(
        `/api/v1/copilot/saml/${encodeURIComponent(email)}`,
        token
      );
      ghUsername = saml.username;
    } catch {
      return null;
    }
  }
  if (!ghUsername) return null;

  const month = osloMonth.format(new Date());
  const [{ distribution }, { credits, error: creditsError }, budget] = await Promise.all([
    getUsageDistribution(token, month),
    getUserDailyCredits(ghUsername, token, 31),
    backendRequest<Budget>("/api/v1/copilot/budget", token).catch(() => null),
  ]);

  if (!distribution) return null;

  // BigQuery returns date-only YYYY-MM-DD rows in a rolling UTC window.
  const currentMonthRows = credits.filter(({ day }) => day.startsWith(`${month}-`));
  const currentUserCredits =
    creditsError || currentMonthRows.length === 0 ? null : currentMonthRows.reduce((sum, c) => sum + c.credits, 0);
  // The marker is always measured against the standard limit, like the bars; påfyll is shown as its own line.
  const budgetKnown = budget?.budgetAmount != null && (budget.budgetKnown ?? budget.budgetAmount !== 0);
  const ownLimitUsd =
    budget && budgetKnown && (budget.isOverride || budget.budgetAmount > budget.defaultBudget)
      ? budget.budgetAmount
      : null;

  return (
    <VStack gap="space-8">
      <LinkableHeading size="small" level="3">
        Din plassering i Nav
      </LinkableHeading>
      <UsageDistributionChart
        distribution={distribution}
        currentUserCredits={currentUserCredits}
        ownLimitUsd={ownLimitUsd}
      />
    </VStack>
  );
}
