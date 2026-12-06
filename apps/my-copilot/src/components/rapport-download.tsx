import { PeriodPicker } from "@/components/admin/period-picker";

/** «Last ned rapport» for /admin/kostnad: opens the print page for the chosen year, which also links to the JSON. */
export function RapportDownload() {
  const thisYear = new Date().getUTCFullYear();
  const years = Array.from({ length: thisYear - 2025 }, (_, i) => thisYear - i);
  return (
    <PeriodPicker
      action="/admin/kostnad/rapport"
      name="year"
      label="År for rapport"
      value={String(thisYear)}
      options={years.map((year) => ({
        value: String(year),
        label: year === thisYear ? `${year} hittil` : String(year),
      }))}
      searchParams={{}}
      submitLabel="Last ned rapport"
      filter={false}
      size="small"
    />
  );
}
