import { SectionError } from "@/components/error-state";

const list = new Intl.ListFormat("nb-NO");

export function MissingDataAlert({ sources, summary = false }: { sources: string[]; summary?: boolean }) {
  if (!sources.length) return null;

  return (
    <SectionError
      variant="warning"
      message={`${summary ? "Tallgrunnlaget er ufullstendig. " : ""}Vi fikk ikke hentet ${list.format(sources)}. Disse tallene er ukjente, ikke null. Prøv igjen senere.`}
    />
  );
}
