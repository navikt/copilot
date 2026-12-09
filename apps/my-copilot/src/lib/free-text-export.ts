import { type Loaded, benefitLabel, label } from "@/lib/budget-raise";

// Owner decision 2026-12-09: free text for a theme analysis. Only these four columns, never who wrote it.
export const FREE_TEXT_COLUMNS = ["month", "category", "expected_value", "free_text"] as const;
export const NOT_FETCHED = "kunne ikke hentes";

export interface FreeTextSource {
  id: string;
  category: string;
  expectedValue: string;
}

// Quote every field; prefix a quote mark so a spreadsheet never runs a cell as a formula.
export function csvField(value: string): string {
  const safe = /^(?:[ \n]*[=+\-@]|[\t\r])/.test(value) ? `'${value}` : value;
  return `"${safe.replaceAll('"', '""')}"`;
}

export function freeTextCsv(rows: { month: string; category: string; expectedValue: string; freeText: string }[]) {
  const lines = [
    FREE_TEXT_COLUMNS.join(";"),
    ...rows.map((r) => [r.month, r.category, r.expectedValue, r.freeText].map(csvField).join(";")),
  ];
  return `﻿${lines.join("\r\n")}\r\n`;
}

// shortcut: fixed 4 parallel reads, each writes one audit row; make it adaptive if exports get large.
export async function fetchFreeTexts(
  month: string,
  sources: FreeTextSource[],
  fetchOne: (id: string) => Promise<Loaded<{ freeText: string | null }>>,
  onProgress: (done: number) => void
) {
  const out: { month: string; category: string; expectedValue: string; freeText: string }[] = new Array(sources.length);
  let next = 0;
  let done = 0;
  let failed = 0;
  const worker = async () => {
    while (next < sources.length) {
      const i = next++;
      const s = sources[i];
      const res = await fetchOne(s.id).catch(() => ({ error: "failed" }) as const);
      const ok = "data" in res && typeof res.data?.freeText === "string";
      if (!ok) failed++;
      out[i] = {
        month,
        category: label(s.category),
        expectedValue: benefitLabel(s.expectedValue),
        freeText: ok ? res.data.freeText! : NOT_FETCHED,
      };
      onProgress(++done);
    }
  };
  await Promise.all(Array.from({ length: Math.min(4, sources.length) }, worker));
  return { rows: out, failed };
}
