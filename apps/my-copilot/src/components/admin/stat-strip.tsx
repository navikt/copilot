import { BodyShort, HGrid, VStack } from "@navikt/ds-react";
import type { ReactNode } from "react";
import { StatCard, StatCardValue } from "@/components/admin/stat-card";
import { formatNumber } from "@/lib/format";

export function StatStrip({ children, columns = 4 }: { children: ReactNode; columns?: 3 | 4 | 5 }) {
  return (
    <HGrid columns={{ xs: 1, sm: 2, lg: columns }} gap="space-16">
      {children}
    </HGrid>
  );
}

export function CountStatCard({
  label,
  count,
  suppressed,
  description,
}: {
  label: string;
  count: number | null;
  suppressed: boolean;
  description: string;
}) {
  const hidden = suppressed || (count !== null && count > 0 && count < 5);
  return (
    <StatCard title={label}>
      <VStack gap="space-4">
        <StatCardValue compact={hidden || count === null}>
          {hidden ? "Skjult" : count === null ? "Ikke tilgjengelig" : formatNumber(count)}
        </StatCardValue>
        <BodyShort size="small" textColor="subtle">
          {description}
        </BodyShort>
      </VStack>
    </StatCard>
  );
}
