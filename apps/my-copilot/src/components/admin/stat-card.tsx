import { Box, Heading, Label } from "@navikt/ds-react";
import { useId, type ReactNode } from "react";

export function StatCard({
  title,
  children,
  heading = "h3",
}: {
  title: string;
  children: ReactNode;
  heading?: "h2" | "h3";
}) {
  const id = useId();
  return (
    <Box
      as="section"
      aria-labelledby={id}
      padding={heading === "h2" ? { xs: "space-8", sm: "space-16" } : "space-16"}
      borderWidth="1"
      borderRadius="8"
      borderColor="neutral-subtle"
    >
      <Label as={heading} size="small" id={id}>
        {title}
      </Label>
      {children}
    </Box>
  );
}

export function StatCardValue({ children, compact }: { children: ReactNode; compact?: boolean }) {
  return (
    <Heading as="p" size={compact ? "medium" : "xlarge"}>
      {children}
    </Heading>
  );
}
