import { label } from "@/lib/budget-raise";

export function benefitLabel(code: string): string {
  const text = label(code);
  return typeof text === "string" ? text : code;
}

export function countsAsExtraBudget({ status }: { status: string }): boolean {
  return status === "applied" || status === "expired";
}
