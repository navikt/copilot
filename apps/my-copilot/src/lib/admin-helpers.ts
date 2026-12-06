export function countActiveFilters(values: readonly string[], ...singleValues: (string | null)[]) {
  return values.length + singleValues.filter(Boolean).length;
}

export function removeFilterValue<T extends string>(values: readonly T[], value: T): T[] {
  return values.filter((selected) => selected !== value);
}
