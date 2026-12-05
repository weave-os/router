import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import test from "node:test";

const workflowsDir = new URL("../workflows/", import.meta.url);

const workflows = readdirSync(workflowsDir)
  .filter((name) => /\.ya?ml$/.test(name))
  .map((name) => ({ name, lines: readFileSync(new URL(name, workflowsDir), "utf8").split("\n") }));

test("every remote action and reusable workflow is pinned to a full commit SHA with a version comment", () => {
  const unpinned = [];
  for (const { name, lines } of workflows) {
    lines.forEach((line, index) => {
      const match = line.match(/^\s*(?:-\s+)?uses:\s*(\S+)\s*(#.*)?$/);
      if (!match) return;
      const [, reference, comment] = match;
      if (reference.startsWith("./") || reference.startsWith("docker://")) return;
      const pinned = /@[0-9a-f]{40}$/.test(reference) && /^#\s*v\d+(\.\d+)*\b/.test(comment ?? "");
      if (!pinned) unpinned.push(`${name}:${index + 1}: ${line.trim()}`);
    });
  }
  assert.deepEqual(unpinned, [], "pin each `uses:` to a commit SHA followed by `# vX.Y.Z`");
});

test("tool versions installed by setup actions are fixed rather than floating", () => {
  const floating = [];
  for (const { name, lines } of workflows) {
    lines.forEach((line, index) => {
      if (/^\s*version:\s*["']?latest["']?\s*(#.*)?$/.test(line)) floating.push(`${name}:${index + 1}: ${line.trim()}`);
    });
  }
  assert.deepEqual(floating, []);
});
