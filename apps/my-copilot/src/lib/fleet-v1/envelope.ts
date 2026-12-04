import type { Environment } from "./env";
import { unavailable } from "./errors";

export type Item<T> = { environment: Environment; data: T };
export type Answer<T> = {
  environment: Environment;
  state: "ok" | "notFound" | "unavailable";
  items?: Item<T>[];
  nextCursor?: string;
  error?: { code: string };
};

export function readEnvelope<T>(answers: Answer<T>[], detail: boolean) {
  const items: Item<T>[] = [];
  const results: Omit<Answer<T>, "items">[] = [];
  for (const { items: page = [], ...result } of answers) {
    const { environment, state } = result;
    if (results.some((r) => r.environment === environment)) continue;
    if (
      answers.filter((a) => a.environment === environment).length > 1 ||
      !["ok", "notFound", "unavailable"].includes(state) ||
      page.some((item) => item.environment !== environment)
    ) {
      results.push({ environment, state: "unavailable", error: unavailable().body });
    } else {
      results.push(result);
      if (state === "ok") items.push(...page);
    }
  }
  const ok = results.some((r) => r.state === "ok");
  const incomplete = results.some((r) => r.state === "unavailable");
  const status = !results.length || (!ok && incomplete) ? 503 : detail && !ok ? 404 : 200;
  const error = status === 503 ? unavailable().body : status === 404 ? { code: "not_found" } : undefined;
  return {
    status,
    body: {
      items,
      results,
      complete: !incomplete && !results.some((r) => r.nextCursor),
      ...(error && { error }),
    },
  };
}
