import { readFileSync, readdirSync } from "node:fs";
import path from "node:path";
import { describe, expect, it } from "vitest";

// #3630: fleet-control looks up the Entra client id itself, so no /fleet form or request carries one.
const SRC = path.resolve(__dirname, "../../..");
const FIELD = new RegExp(["entra", "ClientID"].join(""), "i");

const files = (dir: string): string[] =>
  readdirSync(dir, { withFileTypes: true }).flatMap((e) =>
    e.isDirectory() ? files(path.join(dir, e.name)) : /\.tsx?$/.test(e.name) ? [path.join(dir, e.name)] : []
  );

describe("agent profile client id", () => {
  it("is not an input or a type anywhere in the app", () => {
    const hits = files(SRC)
      .filter((f) => !f.endsWith("no-client-id-input.test.ts") && FIELD.test(readFileSync(f, "utf8")))
      .map((f) => path.relative(SRC, f));
    expect(hits).toEqual([]);
  });
});
