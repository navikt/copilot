import { describe, expect, it } from "vitest";
import { checkReason, reasonLength } from "./reason";

describe("checkReason", () => {
  it("counts characters like fleet-control's reasonText", () => {
    expect(reasonLength("æøå")).toBe(3);
    expect(checkReason("ø".repeat(500))).toBeNull();
    expect(checkReason("ø".repeat(501))).toBe("Skriv en begrunnelse på høyst 500 tegn.");
    expect(checkReason("")).toBe("Skriv en begrunnelse på høyst 500 tegn.");
  });

  it("counts bytes where fleet-control does", () => {
    expect(checkReason("ø".repeat(250), 500, "bytes")).toBeNull();
    expect(checkReason("ø".repeat(251), 500, "bytes")).toMatch(/Æ, ø og å teller som to/);
  });
});
