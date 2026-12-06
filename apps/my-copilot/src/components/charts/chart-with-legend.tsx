import { Button, HStack } from "@navikt/ds-react";
import type { ReactNode } from "react";
import { axSeries } from "@/lib/chart-utils";

export function ChartWithLegend({
  children,
  items,
  onToggle,
  legendClassName,
}: {
  children: ReactNode;
  items: { label: string; color: number | string; hidden: boolean }[];
  onToggle: (label: string, hidden: boolean) => void;
  legendClassName?: string;
}) {
  return (
    <div className="flex h-full min-w-0 flex-col">
      <div className="relative min-h-0 flex-1" data-event-plot>
        {children}
      </div>
      <HStack justify="center" wrap className={legendClassName}>
        {items.map(({ label, color, hidden }) => (
          <Button
            key={label}
            type="button"
            size="xsmall"
            variant="tertiary"
            data-color="neutral"
            className="min-h-[44px] min-w-[44px] max-w-full whitespace-normal"
            aria-pressed={!hidden}
            icon={
              <span
                aria-hidden
                className="size-2 rounded-full"
                style={{
                  backgroundColor: typeof color === "number" ? `var(--ax-${axSeries[color % axSeries.length]})` : color,
                }}
              />
            }
            onClick={() => onToggle(label, hidden)}
          >
            <span className={hidden ? "line-through" : undefined}>{label}</span>
          </Button>
        ))}
      </HStack>
    </div>
  );
}
