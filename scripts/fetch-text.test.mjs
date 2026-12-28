#!/usr/bin/env node
/**
 * Runs the three sync scripts with a stubbed fetch, so each one is checked to
 * retry a temporary error and to keep its exit codes. No network.
 *
 * Usage: node --test scripts/fetch-text.test.mjs
 */

import { test } from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";

// `parseError` is what each script says about the body "{}": seeing it proves
// the script got past the fetch.
const SCRIPTS = [
  { script: "sync-model-pricing.mjs", urls: 1, parseError: /parsed 0 models/ },
  { script: "sync-copilot-models.mjs", urls: 1, parseError: /no github-copilot provider/ },
  { script: "sync-local-models.mjs", urls: 3, parseError: /Failed: (?!HTTP)/ },
];

/** Run `script --check`; each URL answers with `answers` in turn, the last one repeating. */
function run(script, answers) {
  const stub = `
    const answers = ${JSON.stringify(answers)};
    const calls = {};
    const delays = [];
    const realSetTimeout = globalThis.setTimeout;
    globalThis.setTimeout = (fn, ms) => { delays.push(ms); return realSetTimeout(fn, 0); };
    globalThis.fetch = async (url) => {
      const n = calls[url] = (calls[url] ?? 0) + 1;
      const answer = answers[Math.min(n, answers.length) - 1];
      if (answer === "network") throw new TypeError("fetch failed");
      if (answer === "drop") return { ok: true, status: 200, text: async () => { throw new TypeError("terminated"); } };
      if (typeof answer === "number") return new Response("", { status: answer });
      return new Response(answer);
    };
    process.on("exit", () => console.log("STUB" + JSON.stringify({ calls: Object.values(calls), delays })));
  `;
  const res = spawnSync(
    process.execPath,
    [
      "--import",
      `data:text/javascript;base64,${Buffer.from(stub).toString("base64")}`,
      fileURLToPath(new URL(script, import.meta.url)),
      "--check",
    ],
    { encoding: "utf8" },
  );
  return { ...res, ...JSON.parse(res.stdout.match(/^STUB(.*)$/m)[1]) };
}

for (const { script, urls, parseError } of SCRIPTS) {
  for (const temporary of ["network", "drop", 429, 503]) {
    test(`${script} retries after ${temporary}`, () => {
      const res = run(script, [temporary, "{}"]);
      assert.deepEqual(res.calls, Array(urls).fill(2));
      assert.match(res.stderr, parseError);
    });
  }

  test(`${script} exits 1 when the error lasts`, () => {
    const res = run(script, [503]);
    assert.equal(res.status, 1);
    assert.match(res.stderr, /Failed: HTTP 503/);
    assert.equal(Math.max(...res.calls), 4);
    assert.deepEqual([...new Set(res.delays)], [1000, 3000, 9000]);
  });

  test(`${script} does not retry a 404`, () => {
    const res = run(script, [404]);
    assert.equal(res.status, 1);
    assert.deepEqual(res.calls, Array(urls).fill(1));
  });
}

test("a moved catalog still exits 2 after a retry", () => {
  const models = Object.fromEntries(
    ["a", "b", "c", "d", "e"].map((id) => [id, { name: id }]),
  );
  const feed = JSON.stringify({ "github-copilot": { models } });
  assert.equal(run("sync-copilot-models.mjs", [503, feed]).status, 2);
});
