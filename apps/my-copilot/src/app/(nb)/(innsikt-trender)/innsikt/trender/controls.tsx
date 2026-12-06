import { Checkbox } from "@navikt/ds-react";
import { AdminFilters } from "@/components/admin/admin-filters";
import {
  periodFilterChips,
  queryFilterChip,
  searchParamEntries,
  type SearchParams,
} from "@/components/admin/period-picker";
import { QuerySelectForm } from "@/components/query-select-form";
import { PERIODS } from "@/lib/trends";

const action = "/innsikt/trender";

export function PeriodSelect({
  value,
  all,
  searchParams,
}: {
  value: string;
  all: boolean;
  searchParams: SearchParams;
}) {
  const chips = periodFilterChips(
    action,
    "periode",
    searchParams,
    [...PERIODS],
    searchParams.periode === value ? [value] : [],
    false
  );
  if (all) chips.push(queryFilterChip(action, searchParams, "hendelser", "Alle hendelser"));

  return (
    <AdminFilters chips={chips} submit nativeFallback>
      <QuerySelectForm
        action={action}
        formLabel="Velg periode"
        label="Periode"
        name="periode"
        value={value}
        options={PERIODS}
        before={searchParamEntries(searchParams).map(([name, item], index) =>
          name === "periode" || name === "hendelser" ? null : (
            <input key={index} type="hidden" name={name} value={item} />
          )
        )}
        after={
          <Checkbox key={String(all)} name="hendelser" value="alle" defaultChecked={all}>
            Vis alle hendelser i diagrammene
          </Checkbox>
        }
      />
    </AdminFilters>
  );
}
