import { ExclamationmarkTriangleIcon } from "@navikt/aksel-icons";
import { Alert, BodyShort } from "@navikt/ds-react";

const list = new Intl.ListFormat("nb-NO");

export function MissingDataAlert({ sources }: { sources: string[] }) {
  if (!sources.length) return null;

  return (
    <Alert variant="warning" size="small" role="alert">
      Tallgrunnlaget er ufullstendig. Vi fikk ikke hentet {list.format(sources)}. Prøv igjen senere.
    </Alert>
  );
}

export function MissingDataNote({ message }: { message: string }) {
  return (
    <BodyShort size="small">
      <ExclamationmarkTriangleIcon aria-hidden className="inline align-text-bottom text-[var(--ax-text-warning)]" />{" "}
      {message}
    </BodyShort>
  );
}
