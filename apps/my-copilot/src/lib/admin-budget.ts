export { benefitLabel } from "@/lib/budget-raise";

export function countsAsExtraBudget({ status }: { status: string }): boolean {
  return status === "applied" || status === "expired";
}
