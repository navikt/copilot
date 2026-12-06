import { readFileSync, writeFileSync } from "node:fs";
import { expect, it } from "vitest";
import { getArticle, getArticleSlugs } from "./news";

it("keeps the API reaction allowlist in sync with published article routes", () => {
  const allowlist = "../copilot-api/internal/feedback/news-article-paths.txt";
  const paths = [
    ...getArticleSlugs()
      .filter((slug) => getArticle(slug))
      .map((slug) => `/nyheter/${slug}`),
    ...getArticleSlugs("en")
      .filter((slug) => getArticle(slug, "en"))
      .map((slug) => `/en/news/${slug}`),
    "/nyheter/undersokelsen-hosten-2026",
    "/nyheter/utviklerundersokelsen-2026",
  ];
  const expected = [...new Set(paths)].sort().join("\n") + "\n";
  if (process.env.UPDATE_NEWS_REACTION_PATHS === "1") writeFileSync(allowlist, expected);
  expect(
    readFileSync(allowlist, "utf8"),
    "Run UPDATE_NEWS_REACTION_PATHS=1 pnpm exec vitest run src/lib/news-reaction-paths.test.ts"
  ).toBe(expected);
});
