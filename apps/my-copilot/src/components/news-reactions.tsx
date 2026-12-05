"use client";

import { Button } from "@navikt/ds-react";
import { useEffect, useId, useRef, useState, useSyncExternalStore } from "react";
import { NEWS_REACTIONS, type ReactionKey, type ReactionTotals } from "@/lib/news-reactions";
import type { NewsLang } from "@/lib/news-types";

const changeEvent = "news-reactions-changed";
const reactionKey = (page: string, key: ReactionKey) => `news-reactions:${page}:${key}`;

function subscribe(listener: () => void) {
  window.addEventListener("storage", listener);
  window.addEventListener(changeEvent, listener);
  return () => {
    window.removeEventListener("storage", listener);
    window.removeEventListener(changeEvent, listener);
  };
}

export function NewsReactions({ page, lang = "nb" }: { page: string; lang?: NewsLang }) {
  const id = useId();
  const selected = useSyncExternalStore(
    subscribe,
    () => {
      try {
        return NEWS_REACTIONS.filter(({ key }) => localStorage.getItem(reactionKey(page, key)) === "1")
          .map(({ key }) => key)
          .join(",");
      } catch {
        return "";
      }
    },
    () => ""
  ).split(",");
  const pending = useRef(new Set<string>());
  const [confirmed, setConfirmed] = useState<string[]>([]);
  const [totals, setTotals] = useState<ReactionTotals>();
  const [error, setError] = useState(false);
  const english = lang === "en";
  const loadError = english
    ? "Could not load reactions. Reload the page."
    : "Kunne ikke hente reaksjoner. Last inn siden på nytt.";
  const sendError = english ? "Could not confirm the reaction." : "Kunne ikke bekrefte reaksjonen.";
  const numberFormat = new Intl.NumberFormat(english ? "en-GB" : "nb-NO");
  const compactFormat = new Intl.NumberFormat(english ? "en-GB" : "nb-NO", {
    notation: "compact",
    maximumFractionDigits: 0,
  });

  useEffect(() => {
    const abort = new AbortController();
    fetch(`/api/feedback?${new URLSearchParams({ page })}`, { credentials: "omit", signal: abort.signal })
      .then(async (response) => {
        if (!response.ok) throw new Error("Could not read reaction totals");
        const data = (await response.json()) as ReactionTotals;
        if (!abort.signal.aborted) setTotals(data);
      })
      .catch(() => {
        if (!abort.signal.aborted) setError(true);
      });
    return () => abort.abort();
  }, [page]);

  async function react(key: ReactionKey) {
    const storageKey = reactionKey(page, key);
    if (!totals || selected.includes(key) || confirmed.includes(storageKey) || pending.current.has(storageKey)) return;
    pending.current.add(storageKey);
    setError(false);

    try {
      const response = await fetch("/api/feedback", {
        method: "POST",
        credentials: "omit",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ page, item: `reaction:${key}`, useful: true }),
      });
      if (!response.ok) throw new Error("Could not confirm reaction");

      setConfirmed((current) => [...current, storageKey]);
      setTotals((current) => current && { ...current, [key]: current[key] + 1 });
      try {
        localStorage.setItem(storageKey, "1");
        window.dispatchEvent(new Event(changeEvent));
      } catch {
        // Keep the confirmed reaction for this visit if storage is unavailable.
      }
    } catch {
      setError(true);
    } finally {
      pending.current.delete(storageKey);
    }
  }

  return (
    <div className="print-hidden">
      <div
        role="group"
        aria-label={english ? "Reactions to the article" : "Reaksjoner på artikkelen"}
        className="grid w-full max-w-72 grid-cols-4 gap-(--ax-space-4)"
      >
        {NEWS_REACTIONS.map(({ key, emoji, nb, en }) => {
          const pressed = selected.includes(key) || confirmed.includes(reactionKey(page, key));
          const count = totals?.[key];
          const label = count === undefined ? undefined : numberFormat.format(count);
          return (
            <Button
              key={key}
              type="button"
              size="small"
              variant={pressed ? "primary" : "secondary"}
              aria-label={english ? `React with ${en}` : `Reager med ${nb}`}
              aria-pressed={pressed}
              aria-disabled={pressed || !totals}
              aria-describedby={`${id}-${key}`}
              style={{ paddingInline: "var(--ax-space-4)", gap: "var(--ax-space-4)" }}
              onClick={() => void react(key)}
            >
              <span aria-hidden="true">{emoji}</span>
              <span aria-hidden="true" className="min-w-0 truncate tabular-nums" title={label}>
                {count === undefined ? "–" : count < 1000 ? label : compactFormat.format(count)}
              </span>
              <span id={`${id}-${key}`} className="sr-only" aria-live="polite">
                {label}
              </span>
            </Button>
          );
        })}
      </div>
      <div className="grid">
        <p aria-hidden="true" className="invisible col-start-1 row-start-1">
          {loadError}
        </p>
        <p role="alert" className="col-start-1 row-start-1">
          {error && (totals ? sendError : loadError)}
        </p>
      </div>
    </div>
  );
}
