import { bindingName, parseRepo, reasonOk } from "./repo-tilgang";

describe("parseRepo", () => {
  it.each(["navikt/copilot", "navikt/a.b_c-d", "a/b", "nav-ikt/x"])("takes %s", (s) => {
    expect(parseRepo(s)).not.toBeNull();
  });
  it.each([
    "https://github.com/navikt/copilot",
    "github.com/navikt/copilot",
    "navikt/copilot/",
    "navikt",
    "/copilot",
    "navikt/",
    "../copilot",
    "navikt/..",
    "navikt/a..b",
    "navikt/.",
    " navikt/copilot",
    "navikt/copilot ",
    "navikt/co pilot",
    "navikt/copilot\n",
    "-navikt/copilot",
    "nav--ikt/copilot",
    "navikt/copilot?x=1",
    "navikt/copilot#x",
    "navikt/%2e%2e",
    "navikt/" + "a".repeat(101),
    "a".repeat(40) + "/x",
  ])("refuses %j", (s) => {
    expect(parseRepo(s)).toBeNull();
  });
});

describe("reasonOk counts like fleet-control's reasonText: trimmed runes, 1 to 500", () => {
  it("takes 500 characters and refuses 501", () => {
    expect(reasonOk("a".repeat(500))).toBe(true);
    expect(reasonOk("a".repeat(501))).toBe(false);
  });
  it("counts runes, not bytes or UTF-16 units", () => {
    expect(reasonOk("ø".repeat(500))).toBe(true); // 1000 bytes
    expect(reasonOk("😀".repeat(500))).toBe(true); // 1000 UTF-16 units, 2000 bytes
    expect(reasonOk("😀".repeat(501))).toBe(false);
  });
  it("trims before counting and refuses blank", () => {
    expect(reasonOk(`  ${"a".repeat(500)}  `)).toBe(true);
    expect(reasonOk("   ")).toBe(false);
    expect(reasonOk("")).toBe(false);
  });
});

describe("bindingName", () => {
  it("is a DNS label of at most 63 with the time suffix", () => {
    const n = bindingName("My_Repo.JS" + "x".repeat(80), 1);
    expect(n).toMatch(/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/);
    expect(bindingName("My_Repo.js", 36)).toBe("my-repo-js-10");
    expect(bindingName("___", 1)).toBe("repo-1");
  });
});
