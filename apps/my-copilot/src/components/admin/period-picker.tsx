import { Button, HStack, Select } from "@navikt/ds-react";
import { AdminFilters } from "./admin-filters";

export type SearchParams = Record<string, string | string[] | undefined>;

export function searchParamEntries(params: SearchParams): [string, string][] {
  return Object.entries(params).flatMap(([name, value]) => {
    const values = typeof value === "string" ? [value] : (value ?? []);
    return values.map((item): [string, string] => [name, item]);
  });
}

type Field = { label: string; value: string };

export function queryFilterChip(action: string, searchParams: SearchParams, name: string, label: string) {
  const query = new URLSearchParams(searchParamEntries(searchParams));
  query.delete(name);
  return { id: name, label, href: query.size ? `${action}?${query}` : action };
}

export function periodFilterChips(
  action: string,
  name: string,
  searchParams: SearchParams,
  options: Field[],
  values: string[],
  multi: boolean
) {
  return values.flatMap((value) => {
    const option = options.find((item) => item.value === value);
    if (!value || !option) return [];
    const query = new URLSearchParams(searchParamEntries(searchParams));
    query.delete(name);
    if (multi) {
      const remaining = values.filter((item) => item !== value);
      // An empty second slot distinguishes a cleared picker from an old or missing selection URL.
      query.set(name, remaining.length < 2 ? `${remaining[0] ?? ""},` : remaining.join(","));
    }
    return [{ id: value, label: option.label, href: query.size ? `${action}?${query}` : action }];
  });
}

export function PeriodPicker({
  action,
  name,
  label,
  value,
  options,
  searchParams,
  submitLabel,
  second,
  appliedValues = searchParams[name] === value ? [value] : [],
  size,
  filter = true,
}: Field & {
  action: string;
  name: string;
  options: Field[];
  searchParams: SearchParams;
  submitLabel: string;
  second?: Field;
  appliedValues?: string[];
  size?: "small";
  filter?: boolean;
}) {
  const fields = second ? [{ label, value }, second] : [{ label, value }];
  const form = (
    <form method="get" action={action}>
      {searchParamEntries(searchParams).map(([key, item], index) =>
        key === name ? null : <input key={index} type="hidden" name={key} value={item} />
      )}
      <HStack gap="space-8" align="end" wrap>
        {fields.map((field) => (
          <Select
            key={`${field.label}:${field.value}`}
            label={field.label}
            name={name}
            defaultValue={field.value}
            size={size}
            required
          >
            {options.map((option) => (
              <option key={option.value} value={option.value} disabled={option.value === ""}>
                {option.label}
              </option>
            ))}
          </Select>
        ))}
        <Button type="submit" variant="secondary" size={size}>
          {submitLabel}
        </Button>
      </HStack>
    </form>
  );
  return (
    <div className="print-hidden">
      {filter ? (
        <AdminFilters chips={periodFilterChips(action, name, searchParams, options, appliedValues, !!second)} submit>
          {form}
        </AdminFilters>
      ) : (
        form
      )}
    </div>
  );
}
