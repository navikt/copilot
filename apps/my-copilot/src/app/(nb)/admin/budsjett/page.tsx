import type { Metadata } from "next";
import { Box } from "@navikt/ds-react";
import { AdminBudget } from "@/components/admin-budget";
import { PageHero } from "@/components/page-hero";
import { requireAdmin } from "@/lib/auth";

export const metadata: Metadata = {
  title: "Budsjett og påfyll",
  description: "Påfyll av Copilot-budsjettet, for team copilot.",
  robots: { index: false, follow: false },
};

// Shows GitHub logins and free text, so it is its own page (PRD #3254). The layout is the gate; this call guards it too.
export default async function AdminBudgetPage() {
  await requireAdmin();
  return (
    <main id="hovedinnhold" tabIndex={-1}>
      <PageHero
        title="Budsjett og påfyll"
        description="Hvem som har fylt på budsjettet sitt, hva påfyllet skal brukes til og hva det koster."
      />
      <div className="max-w-7xl mx-auto">
        <Box
          paddingBlock={{ xs: "space-16", sm: "space-20", md: "space-24" }}
          paddingInline={{ xs: "space-16", sm: "space-20", md: "space-32", lg: "space-40" }}
        >
          <AdminBudget />
        </Box>
      </div>
    </main>
  );
}
