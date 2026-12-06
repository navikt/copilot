import { expect, it } from "vitest";
import { readEnvelope, type Answer } from "./envelope";

const good = {
  environment: "dev-gcp",
  state: "ok",
  items: [{ environment: "dev-gcp", data: "dev" }],
} as const satisfies Answer<string>;

it("rejects all answers for a repeated environment", () => {
  const merged = readEnvelope([good, good], false);
  expect(merged.status).toBe(503);
  expect(merged.body).toEqual({
    items: [],
    results: [{ environment: "dev-gcp", state: "unavailable", error: { code: "dependency_unavailable" } }],
    complete: false,
    error: { code: "dependency_unavailable" },
  });
});

it("rejects an item tagged with a different environment than its answer", () => {
  const merged = readEnvelope([{ ...good, items: [{ environment: "prod-gcp", data: "wrong" }] }], false);
  expect(merged.status).toBe(503);
  expect(merged.body.items).toEqual([]);
});

it("rejects an unknown environment result state", () => {
  const merged = readEnvelope([{ ...good, state: "future" } as unknown as Answer<string>], false);
  expect(merged.status).toBe(503);
});

it("returns 503 for zero environment answers", () => expect(readEnvelope([], false).status).toBe(503));
