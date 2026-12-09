// Reason limits counted the way fleet-control counts them, so the BFF never refuses what fleet-control takes.

/** Characters as fleet-control counts them (utf8.RuneCountInString): code points. */
export const reasonLength = (s: string) => [...s].length;

/** The Norwegian error text for a trimmed reason that is empty or too long, or null when it is fine. */
export function checkReason(s: string, max = 500): string | null {
  if (s && reasonLength(s) <= max) return null;
  return `Skriv en begrunnelse på høyst ${max} tegn.`;
}
