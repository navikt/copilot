"use client";

import { ErrorSummary, LocalAlert } from "@navikt/ds-react";

export type FieldErrors = Partial<Record<string, string>>;

export function Errors({ errors, refEl }: { errors: FieldErrors; refEl: React.RefObject<HTMLDivElement | null> }) {
  const entries = Object.entries(errors).filter(([, v]) => v);
  if (entries.length === 0) return null;
  return (
    <ErrorSummary ref={refEl} heading="Rett dette før du sender inn:">
      {entries.map(([id, msg]) => (
        <ErrorSummary.Item key={id} href={`#${id}`}>
          {msg}
        </ErrorSummary.Item>
      ))}
    </ErrorSummary>
  );
}

export function Message({
  status,
  title,
  children,
}: {
  status: "success" | "warning" | "error" | "announcement";
  title: string;
  children?: React.ReactNode;
}) {
  return (
    <LocalAlert status={status}>
      <LocalAlert.Header>
        <LocalAlert.Title as="h3">{title}</LocalAlert.Title>
      </LocalAlert.Header>
      {children && <LocalAlert.Content>{children}</LocalAlert.Content>}
    </LocalAlert>
  );
}
