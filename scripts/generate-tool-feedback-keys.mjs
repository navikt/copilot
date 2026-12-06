import { readFileSync, writeFileSync } from "node:fs";

const manifest = new URL("../apps/my-copilot/src/lib/copilot-manifest.json", import.meta.url);
const output = new URL("../apps/copilot-api/internal/feedback/tool-item-keys.txt", import.meta.url);
const { items } = JSON.parse(readFileSync(manifest, "utf8"));
const keys = items
  .filter(({ type }) => ["agent", "skill", "instruction"].includes(type))
  .map(({ type, id }) => `${type}:${id}`);
const content = [...new Set(keys)].sort().join("\n") + "\n";

if (process.argv.includes("--check")) {
  if (readFileSync(output, "utf8") !== content) {
    console.error("Stale tool feedback keys. Run mise run generate.");
    process.exitCode = 1;
  }
} else {
  writeFileSync(output, content);
}
