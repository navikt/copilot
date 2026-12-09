// Reason limits counted the way fleet-control counts them, so the BFF never refuses what fleet-control takes.

/** Characters as fleet-control's reasonText counts them (utf8.RuneCountInString): code points. */
export const reasonLength = (s: string) => [...s].length;

/**
 * The Norwegian error text for a trimmed reason that is empty or too long, or null when it is fine.
 * Use "bytes" only where fleet-control checks len() (the kill switch).
 */
export function checkReason(s: string, max = 500, unit: "characters" | "bytes" = "characters"): string | null {
  const size = unit === "bytes" ? new TextEncoder().encode(s).length : reasonLength(s);
  if (s && size <= max) return null;
  return `Skriv en begrunnelse på høyst ${max} tegn.${unit === "bytes" ? " Æ, ø og å teller som to." : ""}`;
}
