import { BodyShort, Heading, HGrid, VStack } from "@navikt/ds-react";
import type { ReactNode } from "react";
import { StatCard } from "@/components/admin/stat-card";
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
        <Heading as="p" size={hidden || count === null ? "medium" : "xlarge"}>
          {hidden ? "Skjult" : count === null ? "Ikke tilgjengelig" : formatNumber(count)}
        </Heading>
        <BodyShort size="small" textColor="subtle">
          {description}
        </BodyShort>
      </VStack>
    </StatCard>
  );
}
