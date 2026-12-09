import { describe, expect, it } from "vitest";
import { NOT_FETCHED, csvField, fetchFreeTexts, freeTextCsv } from "./free-text-export";

// Fake data only.
const source = { id: "0b5c6f3e-1111-4222-8333-444455556666", category: "koding", expectedValue: "spare_tid" };
const extra = { githubLogin: "testbruker", displayName: "Test Testesen", teamId: "team-a" };

describe("free-text export", () => {
  it("writes only month, category, expected value and free text", async () => {
    const { rows } = await fetchFreeTexts(
      "2026-12",
      [{ ...source, ...extra }],
      async () => ({ data: { freeText: "hei" } }),
      () => {}
    );
    const csv = freeTextCsv(rows);
    expect(csv.split("\r\n")[0]).toBe("﻿month;category;expected_value;free_text");
    expect(csv.split("\r\n")[1]).toBe('"2026-12";"Koding";"Spare tid";"hei"');
    for (const leak of [source.id, ...Object.values(extra)]) expect(csv).not.toContain(leak);
  });

  it("quotes separators, quotes and newlines and defuses formulas", () => {
    expect(csvField('a;b "c"\nd')).toBe('"a;b ""c""\nd"');
    for (const f of ["=1+1", "+1", "-1", "@SUM(A1)", "\t=1", " =1+1", "\n=1+1", "  \n-1"])
      expect(csvField(f)).toBe(`"'${f}"`);
    expect(csvField("vanlig")).toBe('"vanlig"');
  });

  it("marks a row that cannot be fetched and keeps going", async () => {
    const progress: number[] = [];
    const ids = ["a", "b", "c", "d", "e"];
    const { rows, failed } = await fetchFreeTexts(
      "2026-12",
      ids.map((id) => ({ ...source, id })),
      async (id) => {
        if (id === "b") return { error: "unavailable" };
        if (id === "d") throw new Error("network");
        return { data: { freeText: `tekst ${id}` } };
      },
      (n) => progress.push(n)
    );
    expect(rows.map((r) => r.freeText)).toEqual(["tekst a", NOT_FETCHED, "tekst c", NOT_FETCHED, "tekst e"]);
    expect(failed).toBe(2);
    expect(progress).toEqual([1, 2, 3, 4, 5]);
  });
});
