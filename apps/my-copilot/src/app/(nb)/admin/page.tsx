import type { Metadata } from "next";
import { BarChartIcon, TasklistIcon, WalletIcon } from "@navikt/aksel-icons";
import { BodyLong, HGrid } from "@navikt/ds-react";
import { NavCard } from "@/components/navigation/nav-card";
import { InsightPage, InsightSection } from "@/components/insight-page";
import { requireAdmin } from "@/lib/auth";

export const metadata: Metadata = {
  title: "Admin",
  description: "Sider for team copilot.",
  robots: { index: false, follow: false },
};

// New admin pages go under /admin and get a card here.
const pages = [
  {
    href: "/admin/kostnad",
    icon: <BarChartIcon aria-hidden fontSize="1.75rem" />,
    title: "Kostnadskontroll",
    description: "Forbruk og grenser for Copilot i Nav.",
  },
  {
    href: "/admin/budsjett",
    icon: <WalletIcon aria-hidden fontSize="1.75rem" />,
    title: "Budsjett og påfyll",
    description: "Hvem som har fylt på budsjettet sitt, og hva påfyllet skal brukes til.",
  },
  {
    href: "/admin/verdi",
    icon: <BarChartIcon aria-hidden fontSize="1.75rem" />,
    title: "Verdi og effekt",
    description: "Kostnad per resultat, kodeagent, kodegjennomgang og kontekstforbruk.",
  },
  {
    href: "/admin/ubrukte-lisenser",
    icon: <BarChartIcon aria-hidden fontSize="1.75rem" />,
    title: "Ubrukte lisenser",
    description: "Registrert Copilot-aktivitet for lisenser i GitHub-organisasjonen navikt.",
  },
  {
    href: "/admin/tilbakemeldinger",
    icon: <BarChartIcon aria-hidden fontSize="1.75rem" />,
    title: "Tilbakemeldinger",
    description: "Svar på om sider og tips var nyttige.",
  },
  {
    href: "/admin/undersokelser",
    icon: <TasklistIcon aria-hidden fontSize="1.75rem" />,
    title: "Undersøkelser",
    description: "Resultater fra brukerundersøkelsene.",
  },
];

export default async function AdminPage() {
  // The layout is the gate. This call keeps the page out of site search and guards it if the layout changes.
  await requireAdmin();
  return (
    <InsightPage title="Admin" description="Sider for team copilot." feedback={false}>
      <InsightSection id="administrasjon" title="Administrasjon">
        <BodyLong>Sidene her er bare for team copilot. Alle andre får «Fant ikke siden».</BodyLong>
        <HGrid gap="space-16" columns={{ xs: 1, sm: 2 }}>
          {pages.map((p) => (
            <NavCard key={p.href} {...p} />
          ))}
        </HGrid>
      </InsightSection>
    </InsightPage>
  );
}
