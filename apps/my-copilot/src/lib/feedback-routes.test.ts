import { globSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { feedbackRouteFor } from "./feedback-routes";

describe("feedbackRouteFor", () => {
  it("resolves every non-admin Norwegian page in src/app to its template", () => {
    const routes = globSync("src/app/(nb)/**/page.tsx").map((file) => {
      const template =
        "/" +
        file
          .replace(/^src\/app\//, "")
          .replace(/\/page\.tsx$/, "")
          .split("/")
          .filter((s) => s && !(s.startsWith("(") && s.endsWith(")")))
          .join("/");
      return template === "/" ? "/" : template.replace(/\/$/, "");
    });

    expect(routes.length).toBeGreaterThan(40);
    for (const template of routes) {
      const sample = template.replace(/\[[^\]]+\]/g, "eksempel");
      if (template === "/admin" || template.startsWith("/admin/")) {
        expect(feedbackRouteFor(sample), template).toBeNull();
      } else {
        expect(feedbackRouteFor(sample), template).toBe(template);
      }
    }
  });

  it("strips query strings and hashes and maps dynamic routes to templates", () => {
    expect(feedbackRouteFor("/nyheter/min-artikkel?ref=forside#top")).toBe("/nyheter/[slug]");
    expect(feedbackRouteFor("/praksis/guide/kom-i-gang/")).toBe("/praksis/guide/[slug]");
    expect(feedbackRouteFor("/nav-pilot/guider/kom-i-gang?x=1")).toBe("/nav-pilot/guider/kom-i-gang");
    expect(feedbackRouteFor("/min-side/budsjett?foo=bar")).toBe("/min-side/budsjett");
  });

  it("returns null for admin, English and unknown routes", () => {
    expect(feedbackRouteFor("/admin")).toBeNull();
    expect(feedbackRouteFor("/admin/kostnad")).toBeNull();
    expect(feedbackRouteFor("/cplt")).toBeNull();
    expect(feedbackRouteFor("/en/news/hello")).toBeNull();
    expect(feedbackRouteFor("/finnes-ikke")).toBeNull();
  });
});
