"use client";

import { BodyShort, Box, Button, Checkbox, ErrorMessage, HStack, Textarea, VStack } from "@navikt/ds-react";
import { ThumbDownIcon, ThumbUpIcon } from "@navikt/aksel-icons";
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
import { MAX_FEEDBACK_TEXT, type FeedbackUsageSummary, type ToolVotes } from "@/lib/feedback-details";
import { FeedbackUsageSummaryView } from "@/components/feedback-usage-summary";

const STORAGE_PREFIX = "ki-utvikling:tilbakemelding:";
const EVENT = "ki-utvikling-tilbakemelding";

// Fallback when localStorage throws (private mode, blocked storage).
const answeredInMemory = new Set<string>();
const submissions = new Map<string, { useful: boolean } | { error: string }>();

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
  submissions.clear();
}

export interface TilbakemeldingProps {
  /** Route template, e.g. "/retningslinjer" or "/min-side/budsjett". */
  page: string;
  /** Optional fixed item identifier, e.g. a budget tip category. */
  item?: string;
  /** Explicit wording variant; defaults to "tip" when item is provided, else "page". */
  variant?: "page" | "tip" | "tool";
  usageSummary?: FeedbackUsageSummary;
  votes?: ToolVotes;
  loadingVotes?: boolean;
  onSubmitted?: (useful: boolean) => void;
}

export function Tilbakemelding(props: TilbakemeldingProps) {
  return <FeedbackForm key={storageKey(props.page, props.item ?? "")} {...props} />;
}

function FeedbackForm({ page, item, variant, usageSummary, votes, loadingVotes, onSubmitted }: TilbakemeldingProps) {
  const normalizedItem = item ?? "";
  const key = storageKey(page, normalizedItem);
  const questionId = useId();
  const [useful, setUseful] = useState<boolean>();
  const [preview, setPreview] = useState<FeedbackUsageSummary>();
  const [freeText, setFreeText] = useState("");
  const [shareUsage, setShareUsage] = useState(false);
  const answered = useSyncExternalStore(
    subscribe,
    () => readAnswered(key),
    () => false
  );
  const submission = useSyncExternalStore(
    subscribe,
    () => submissions.get(key),
    () => undefined
  );
  const pending = submission && "useful" in submission ? submission : undefined;
  const selected = pending?.useful ?? useful;
  const error = submission && "error" in submission ? submission.error : undefined;

  const isTip = (variant ?? (normalizedItem ? "tip" : "page")) === "tip";
  const isTool = variant === "tool";
  const question = isTip ? "Var dette relevant for deg?" : isTool ? "Var verktøyet nyttig?" : "Var dette nyttig?";
  const regionLabel = isTip
    ? "Tilbakemelding på råd"
    : isTool
      ? "Tilbakemelding på verktøy"
      : "Tilbakemelding på siden";

  function selectAnswer(answer: boolean) {
    if (useful === undefined) setPreview(usageSummary);
    setUseful(answer);
  }

  async function send() {
    const current = submissions.get(key);
    if (useful === undefined || loadingVotes || (current && "useful" in current) || readAnswered(key)) return;
    submissions.set(key, { useful });
    window.dispatchEvent(new Event(EVENT));
    if (isTool) setUseful(undefined);
    let failure: string | undefined;
    try {
      const res = await fetch("/api/feedback", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          page,
          item: normalizedItem,
          useful,
          freeText: freeText.trim() ? freeText : undefined,
          ...(shareUsage && preview ? { shareUsage: true, usageSummary: preview } : {}),
        }),
      });
      if (res.ok) {
        markAnswered(key);
        onSubmitted?.(useful);
        return;
      }
      failure =
        res.status === 429
          ? "For mange svar akkurat nå. Prøv igjen om litt."
          : "Kunne ikke sende tilbakemelding. Prøv igjen.";
    } catch {
      failure = "Kunne ikke sende tilbakemelding. Prøv igjen.";
    } finally {
      if (failure) submissions.set(key, { error: failure });
      else submissions.delete(key);
      window.dispatchEvent(new Event(EVENT));
    }
  }

  const thanks = (
    <BodyShort size="small" role="status">
      Takk
    </BodyShort>
  );
  const form = (
    <VStack gap="space-8">
      <HStack gap="space-12" align="center" wrap>
        <BodyShort id={questionId} size="small">
          {question}
        </BodyShort>
        <HStack gap="space-8">
          {[true, false].map((answer) => {
            const label = answer ? "Ja" : "Nei";
            const Icon = answer ? ThumbUpIcon : ThumbDownIcon;
            const voteCount = answer ? votes?.useful : votes?.notUseful;
            const text = isTool ? `${label} ${voteCount ?? "–"}` : label;
            const countId = `${questionId}-${label}`;
            const countDescription =
              voteCount === undefined
                ? "Antall stemmer er ukjent."
                : `${voteCount} ${voteCount === 1 ? "stemme" : "stemmer"} de siste 12 månedene.`;
            return answered ? (
              <HStack key={label} align="center" gap="space-4">
                <Icon aria-hidden />
                <BodyShort size="small">
                  <span aria-hidden>{text}</span>
                  <span className="sr-only">
                    {label}. {countDescription}
                  </span>
                </BodyShort>
              </HStack>
            ) : (
              <Button
                key={label}
                type="button"
                size="small"
                variant={isTool && selected === answer ? "primary" : "secondary"}
                icon={isTool ? <Icon aria-hidden /> : undefined}
                disabled={pending !== undefined}
                aria-pressed={selected === answer}
                aria-describedby={isTool ? `${questionId} ${countId}` : questionId}
                onClick={() => selectAnswer(answer)}
              >
                {text}
                {isTool && (
                  <span id={countId} hidden>
                    {countDescription}
                  </span>
                )}
              </Button>
            );
          })}
        </HStack>
      </HStack>
      {answered && thanks}
      {!answered && selected !== undefined && (
        <VStack gap="space-8">
          <Textarea
            label="Vil du si mer? (valgfritt)"
            description="Ikke skriv personopplysninger eller saksopplysninger. Maks 1 000 tegn."
            size="small"
            disabled={pending !== undefined}
            value={freeText}
            onChange={(event) => setFreeText(Array.from(event.target.value).slice(0, MAX_FEEDBACK_TEXT).join(""))}
          />
          {preview && (
            <>
              <FeedbackUsageSummaryView summary={preview} preview />
              <Checkbox
                size="small"
                checked={shareUsage}
                disabled={pending !== undefined}
                onChange={(e) => setShareUsage(e.target.checked)}
              >
                Del dette sammendraget av bruken min
              </Checkbox>
            </>
          )}
          <HStack>
            <Button
              type="button"
              size="small"
              onClick={() => void send()}
              loading={pending !== undefined || loadingVotes}
            >
              Send tilbakemelding
            </Button>
          </HStack>
        </VStack>
      )}
      {!answered && error && (
        <ErrorMessage size="small" role="alert">
          {error}
        </ErrorMessage>
      )}
    </VStack>
  );
  const content = answered && !isTool ? thanks : form;

  if (isTip || isTool) {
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
