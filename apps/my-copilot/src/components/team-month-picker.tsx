"use client";

import { QuerySelectForm } from "@/components/query-select-form";
import { useRouter } from "next/navigation";
import type { ReactNode } from "react";
import { currentMonthUTC, previousMonth } from "@/lib/month-utils";
import { searchParamEntries, type SearchParams } from "./admin/period-picker";

export const teamMonthLabel = (month: string) =>
  new Date(`${month}-01T00:00:00Z`).toLocaleDateString("nb-NO", {
    month: "long",
    year: "numeric",
    timeZone: "UTC",
  });

export default function TeamMonthPicker({
  month,
  searchParams = {},
  sheet,
  children,
}: {
  month: string;
  searchParams?: SearchParams;
  sheet?: boolean;
  children?: ReactNode;
}) {
  const router = useRouter();
  const current = currentMonthUTC();
  const months: { value: string; label: string }[] = [];
  for (let value = current; value >= "2026-05"; value = previousMonth(value))
    months.push({ value, label: teamMonthLabel(value) });
  return (
    <QuerySelectForm
      action="/innsikt/team"
      formLabel="Velg måned"
      label="Måned"
      name="month"
      value={month}
      options={months}
      submitLabel={sheet ? "Vis resultat" : undefined}
      after={children}
      onSubmit={(event) => {
        // Keep «Vis bare mine team» (?mine=1) when switching month.
        const form = event.currentTarget;
        const query = new URLSearchParams(window.location.search);
        const mine = form.elements.namedItem("mine") as HTMLInputElement;
        mine.disabled = query.get("mine") !== "1";
        if (sheet) {
          event.preventDefault();
          const selected = new FormData(form).get("month") as string;
          form.closest("dialog")?.close();
          if (selected !== month) {
            query.set("month", selected);
            router.push(`/innsikt/team?${query}`, { scroll: false });
          }
        }
      }}
      before={
        <>
          <input type="hidden" name="mine" value="1" disabled={searchParams.mine !== "1"} />
          {searchParamEntries(searchParams).map(([name, item], index) =>
            name === "month" || name === "mine" ? null : <input key={index} type="hidden" name={name} value={item} />
          )}
        </>
      }
    />
  );
}
