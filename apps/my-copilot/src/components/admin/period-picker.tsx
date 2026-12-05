import { Button, HStack, Select } from "@navikt/ds-react";

export type SearchParams = Record<string, string | string[] | undefined>;

export function searchParamEntries(params: SearchParams): [string, string][] {
  return Object.entries(params).flatMap(([name, value]) => {
    const values = typeof value === "string" ? [value] : (value ?? []);
    return values.map((item): [string, string] => [name, item]);
  });
}

type Field = { label: string; value: string };

export function PeriodPicker({
  action,
  name,
  label,
  value,
  options,
  searchParams,
  submitLabel,
  second,
}: Field & {
  action: string;
  name: string;
  options: Field[];
  searchParams: SearchParams;
  submitLabel: string;
  second?: Field;
}) {
  const fields = second ? [{ label, value }, second] : [{ label, value }];
  return (
    <form method="get" action={action} className="print-hidden">
      {searchParamEntries(searchParams).map(([key, item], index) =>
        key === name ? null : <input key={index} type="hidden" name={key} value={item} />
      )}
      <HStack gap="space-8" align="end">
        {fields.map((field) => (
          <Select
            key={`${field.label}:${field.value}`}
            label={field.label}
            name={name}
            defaultValue={field.value}
            required
          >
            {options.map((option) => (
              <option key={option.value} value={option.value} disabled={option.value === ""}>
                {option.label}
              </option>
            ))}
          </Select>
        ))}
        <Button type="submit" variant="secondary">
          {submitLabel}
        </Button>
      </HStack>
    </form>
  );
}
