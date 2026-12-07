"use client";

import { useState, useTransition, type ReactNode } from "react";
import { Alert, BodyLong, BodyShort, Box, Button, HStack, Search, VStack } from "@navikt/ds-react";
import { StatCard, StatCardValue, StatStrip } from "@/components/admin/stat-strip";
import { AdminFilters } from "@/components/admin/admin-filters";
import styles from "@/components/admin/admin-responsive.module.css";
import { InsightSection } from "@/components/insight-page";
import { formatNumber } from "@/lib/format";
import type { FreetextField } from "@/lib/survey";
import { hideFreetext } from "./hide";

function Field({
  field,
  query,
  search,
  onHide,
}: {
  field: FreetextField;
  query: string;
  search: ReactNode;
  onHide: (token: string) => Promise<boolean>;
}) {
  const [failed, setFailed] = useState(false);
  const [pending, startTransition] = useTransition();
  const { texts } = field;
  const shown = texts.filter((t) => t.text.toLowerCase().includes(query.trim().toLowerCase()));

  const hide = (token: string) => {
    if (!window.confirm("Skjule dette svaret? Det forsvinner fra admin og fra eksporten.")) return;
    startTransition(async () => {
      setFailed(!(await onHide(token)));
    });
  };

  return (
    <InsightSection id={`felt-${field.id}`} title={field.question}>
      <StatStrip variant="counters" columns={1}>
        <StatCard title={field.other ? `Svar under «${field.other}»` : "Fritekst"}>
          <StatCardValue size="large">{formatNumber(texts.length)} svar</StatCardValue>
        </StatCard>
      </StatStrip>
      {texts.length > 0 && <div className={styles.inlineFilters}>{search}</div>}
      {failed ? <Alert variant="error">Kunne ikke skjule svaret. Prøv igjen.</Alert> : null}
      {texts.length === 0 ? (
        <BodyShort>Ingen fritekstsvar å vise.</BodyShort>
      ) : shown.length === 0 ? (
        <BodyShort>Ingen svar passer søket.</BodyShort>
      ) : (
        <VStack as="ul" gap="space-8">
          {shown.map((t) => (
            <li key={t.token}>
              <Box padding="space-12" borderRadius="8" background="neutral-soft">
                <HStack align="start" justify="space-between" gap="space-16" wrap={false}>
                  <BodyLong className="whitespace-pre-wrap break-words">{t.text}</BodyLong>
                  <Button size="xsmall" variant="tertiary" disabled={pending} onClick={() => hide(t.token)}>
                    Skjul
                  </Button>
                </HStack>
              </Box>
            </li>
          ))}
        </VStack>
      )}
    </InsightSection>
  );
}

export function FreetextList({ surveyId, fields }: { surveyId: string; fields: FreetextField[] }) {
  const [queries, setQueries] = useState<Record<string, string>>({});
  const [hidden, setHidden] = useState<Record<string, string[]>>({});
  const setQuery = (id: string, value: string) => setQueries((current) => ({ ...current, [id]: value }));
  const visible = fields.map((field) => ({
    ...field,
    texts: field.texts.filter(({ token }) => !hidden[field.id]?.includes(token)),
  }));
  const search = (field: FreetextField, hideLabel: boolean) => (
    <Search
      key={field.id}
      label={`Søk i svarene på «${field.question}»`}
      hideLabel={hideLabel}
      variant="simple"
      size="small"
      value={queries[field.id] ?? ""}
      onChange={(value) => setQuery(field.id, value)}
    />
  );
  const searchable = visible.filter(({ texts }) => texts.length > 0);
  const chips = searchable.flatMap(({ id, question }) => {
    const query = queries[id]?.trim();
    return query ? [{ id, label: `${question}: ${query}`, onRemove: () => setQuery(id, "") }] : [];
  });

  if (fields.length === 0) return <BodyShort>Undersøkelsen har ingen fritekstspørsmål.</BodyShort>;
  return (
    <>
      {searchable.length > 0 && (
        <AdminFilters chips={chips} mobileOnly>
          <VStack gap="space-16">{searchable.map((field) => search(field, false))}</VStack>
        </AdminFilters>
      )}
      {visible.map((field) => (
        <Field
          key={field.id}
          field={field}
          query={queries[field.id] ?? ""}
          search={search(field, true)}
          onHide={async (token) => {
            const ok = await hideFreetext(surveyId, token);
            if (ok) setHidden((current) => ({ ...current, [field.id]: [...(current[field.id] ?? []), token] }));
            return ok;
          }}
        />
      ))}
    </>
  );
}
