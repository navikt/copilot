import { BodyShort, Box, Heading, HGrid, Label, ReadMore, VStack } from "@navikt/ds-react";
import { useId, type ReactNode } from "react";
import { formatNumber } from "@/lib/format";
import styles from "./stat-strip.module.css";

export function StatStrip({
  children,
  columns = 4,
  variant,
}: {
  children: ReactNode;
  columns?: 1 | 2 | 3 | 4 | 5;
  variant: "counters" | "rich";
}) {
  return (
    <HGrid
      className={styles[variant]}
      columns={{ xs: 1, sm: Math.min(columns, 2), lg: columns }}
      gap={{ xs: variant === "counters" ? "space-4" : "space-8", md: "space-16" }}
    >
      {children}
    </HGrid>
  );
}

export function StatCard({ title, children }: { title: string; children: ReactNode }) {
  const id = useId();
  return (
    <Box
      as="section"
      aria-labelledby={id}
      className={styles.card}
      padding={{ xs: "space-8", md: "space-16" }}
      borderWidth="1"
      borderRadius="8"
      borderColor="neutral-subtle"
    >
      <Label as="h3" size="small" id={id} className={styles.label}>
        {title}
      </Label>
      {children}
    </Box>
  );
}

export function StatCardValue({
  children,
  size = "xlarge",
}: {
  children: ReactNode;
  size?: "medium" | "large" | "xlarge";
}) {
  return (
    <Heading as="p" size={size} className={styles.value}>
      {children}
    </Heading>
  );
}

export function StatCardDetails({ children }: { children: ReactNode }) {
  return (
    <ReadMore className={styles.details} header="Vis mer" size="small">
      {children}
    </ReadMore>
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
        <StatCardValue size={hidden || count === null ? "medium" : "xlarge"}>
          {hidden ? "Skjult" : count === null ? "Ikke tilgjengelig" : formatNumber(count)}
        </StatCardValue>
        <BodyShort size="small" textColor="subtle">
          {description}
        </BodyShort>
      </VStack>
    </StatCard>
  );
}
