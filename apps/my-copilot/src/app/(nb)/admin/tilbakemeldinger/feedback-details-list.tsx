"use client";

import { Alert, BodyShort, Box, Button, Modal, VStack } from "@navikt/ds-react";
import { useRef, useState } from "react";
import { FeedbackUsageSummaryView } from "@/components/feedback-usage-summary";
import type { FeedbackDetails } from "@/lib/feedback-details";

export type DetailRow = { id: string; page: string; item: string; useful: boolean };

export function FeedbackDetailsList({ rows }: { rows: DetailRow[] }) {
  const [entry, setEntry] = useState<DetailRow>();
  const [details, setDetails] = useState<FeedbackDetails | null>();
  const pending = useRef<AbortController>(null);

  const groups = Map.groupBy(rows, ({ page, item }) => (item ? `${page} / ${item}` : page));

  async function open(row: DetailRow) {
    pending.current?.abort();
    const request = new AbortController();
    pending.current = request;
    setEntry(row);
    setDetails(undefined);
    try {
      const response = await fetch(`/api/admin/feedback/details?${new URLSearchParams({ id: row.id })}`, {
        cache: "no-store",
        signal: request.signal,
      });
      const data: FeedbackDetails | null = response.ok ? await response.json() : null;
      if (!request.signal.aborted) setDetails(data);
    } catch {
      if (!request.signal.aborted) setDetails(null);
    }
  }

  function close() {
    pending.current?.abort();
    setEntry(undefined);
    setDetails(undefined);
  }

  return (
    <VStack gap="space-8">
      {[...groups].map(([label, entries]) => (
        <details key={label}>
          <summary className="wrap-anywhere">
            {label} ({entries.length})
          </summary>
          <Box paddingBlock="space-8">
            <VStack gap="space-4" align="start">
              {entries.map((row, index) => (
                <Button key={row.id} type="button" variant="tertiary" size="small" onClick={() => void open(row)}>
                  Åpne svar {index + 1} ({row.useful ? "Ja" : "Nei"})
                </Button>
              ))}
            </VStack>
          </Box>
        </details>
      ))}
      <Modal open={!!entry} onClose={close} header={{ heading: "Tilbakemelding" }}>
        <Modal.Body>
          {details === undefined && <BodyShort role="status">Henter tilbakemeldingen …</BodyShort>}
          {details === null && <Alert variant="warning">Kunne ikke åpne tilbakemeldingen.</Alert>}
          {details && (
            <VStack gap="space-12">
              {details.freeText && (
                <BodyShort className="whitespace-pre-wrap wrap-anywhere">{details.freeText}</BodyShort>
              )}
              {details.usageSummary && <FeedbackUsageSummaryView summary={details.usageSummary} />}
            </VStack>
          )}
        </Modal.Body>
      </Modal>
    </VStack>
  );
}
