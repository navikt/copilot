"use client";

import { BodyShort, Box, Button, ErrorMessage, HStack, VStack } from "@navikt/ds-react";
import { usePathname } from "next/navigation";
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { feedbackRouteFor } from "@/lib/feedback-routes";

const STORAGE_PREFIX = "ki-utvikling:tilbakemelding:";
const EVENT = "ki-utvikling-tilbakemelding";

// Fallback when localStorage throws (private mode, blocked storage) and in-flight dedupe.
const answeredInMemory = new Set<string>();
const pendingInMemory = new Set<string>();

function storageKey(page: string, item: string): string {
  return `${STORAGE_PREFIX}${page}:${item}`;
}

function readAnswered(key: string): boolean {
  if (answeredInMemory.has(key)) return true;
  try {
    return localStorage.getItem(key) === "1";
  } catch {
    return false;
  }
}

function markAnswered(key: string): void {
  answeredInMemory.add(key);
  try {
    localStorage.setItem(key, "1");
  } catch {
    // In-memory set still prevents sending twice in this session.
  }
  window.dispatchEvent(new Event(EVENT));
}

function subscribe(onChange: () => void) {
  window.addEventListener(EVENT, onChange);
  window.addEventListener("storage", onChange);
  return () => {
    window.removeEventListener(EVENT, onChange);
    window.removeEventListener("storage", onChange);
  };
}

/** @internal Exposed only for tests to reset module-level memory between runs. */
export function _resetTilbakemeldingMemoryForTest() {
  answeredInMemory.clear();
  pendingInMemory.clear();
}

export interface TilbakemeldingProps {
  /** Route template, e.g. "/retningslinjer" or "/min-side/budsjett". */
  page: string;
  /** Optional fixed item identifier, e.g. a budget tip category. */
  item?: string;
  /** Explicit wording variant; defaults to "tip" when item is provided, else "page". */
  variant?: "page" | "tip";
}

export function Tilbakemelding({ page, item, variant }: TilbakemeldingProps) {
  const normalizedItem = item ?? "";
  const key = storageKey(page, normalizedItem);
  const questionId = useId();
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const answered = useSyncExternalStore(
    subscribe,
    () => readAnswered(key),
    () => false
  );

  const isTip = (variant ?? (normalizedItem ? "tip" : "page")) === "tip";
  const question = isTip ? "Var dette relevant for deg?" : "Var dette nyttig?";
  const regionLabel = isTip ? "Tilbakemelding på råd" : "Tilbakemelding på siden";

  const send = useCallback(
    async (useful: boolean) => {
      if (pendingInMemory.has(key) || readAnswered(key)) return;
      pendingInMemory.add(key);
      setSubmitting(true);
      setError(null);
      try {
        const res = await fetch("/api/feedback", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ page, item: normalizedItem, useful }),
        });
        if (res.ok) {
          markAnswered(key);
        } else if (res.status === 429) {
          setError("For mange svar akkurat nå. Prøv igjen om litt.");
        } else {
          setError("Kunne ikke sende tilbakemelding. Prøv igjen.");
        }
      } catch {
        setError("Kunne ikke sende tilbakemelding. Prøv igjen.");
      } finally {
        pendingInMemory.delete(key);
        setSubmitting(false);
      }
    },
    [key, page, normalizedItem]
  );

  const content = answered ? (
    <BodyShort size="small" role="status">
      Takk
    </BodyShort>
  ) : (
    <VStack gap="space-8">
      <HStack gap="space-12" align="center" wrap>
        <BodyShort id={questionId} size="small">
          {question}
        </BodyShort>
        <HStack gap="space-8">
          <Button
            type="button"
            size="small"
            variant="secondary"
            disabled={submitting}
            aria-describedby={questionId}
            onClick={() => void send(true)}
          >
            Ja
          </Button>
          <Button
            type="button"
            size="small"
            variant="secondary"
            disabled={submitting}
            aria-describedby={questionId}
            onClick={() => void send(false)}
          >
            Nei
          </Button>
        </HStack>
      </HStack>
      {error && (
        <ErrorMessage size="small" role="alert">
          {error}
        </ErrorMessage>
      )}
    </VStack>
  );

  if (isTip) {
    return (
      <div role="group" aria-label={regionLabel}>
        {content}
      </div>
    );
  }

  return <aside aria-label={regionLabel}>{content}</aside>;
}

const PageFeedbackOptOutContext = createContext<((off: boolean) => void) | null>(null);

/** Mount inside a page to hide the shared page-level Tilbakemelding widget on that page. */
export function TilbakemeldingAv() {
  const setOptOut = useContext(PageFeedbackOptOutContext);
  useEffect(() => {
    if (!setOptOut) return;
    setOptOut(true);
    return () => setOptOut(false);
  }, [setOptOut]);
  return null;
}

/** Shared wrapper in SiteShell that places Tilbakemelding at the bottom of content pages. */
export function PageFeedbackShell({ children }: { children: ReactNode }) {
  const pathname = usePathname();
  const [optOutCount, setOptOutCount] = useState(0);
  const setOptOut = useCallback((off: boolean) => {
    setOptOutCount((n) => Math.max(0, n + (off ? 1 : -1)));
  }, []);

  const page = feedbackRouteFor(pathname);

  return (
    <PageFeedbackOptOutContext.Provider value={setOptOut}>
      {children}
      {page && optOutCount === 0 && (
        <div className="max-w-7xl mx-auto print-hidden">
          <Box
            paddingBlock="space-24"
            paddingInline={{ xs: "space-16", sm: "space-20", md: "space-32", lg: "space-40" }}
            borderWidth="1 0 0 0"
            borderColor="neutral-subtle"
          >
            <Tilbakemelding page={page} />
          </Box>
        </div>
      )}
    </PageFeedbackOptOutContext.Provider>
  );
}
