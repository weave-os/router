import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const workflowsDir = new URL("../workflows/", import.meta.url);

// A `pull_request` workflow executes the pull request's merge ref, so any
// selector it runs from the working tree is controlled by the diff it gates. A
// selector that can report "nothing changed" for its own change silently skips
// the checks that would classify it (#2948). These tests pin the invariant: each
// selector is staged from the base revision, and a staging failure gates the
// gated checks ON instead of skipping them.
const SELECTORS = {
  "test.yml": [
    "scripts/go_ci_relevance.sh",
    "scripts/go_ci_relevance_test.sh",
    "scripts/go_ci_evidence_test.sh",
  ],
  "check_non_go.yml": [
    "scripts/changed_non_go_files.sh",
    "scripts/changed_non_go_files_test.sh",
  ],
  "smoke.yml": ["scripts/agent_checks.py", "scripts/smoke"],
};

// Steps whose `run` decides whether a gated check runs, keyed by the workflow.
// None of them may invoke a selector from the pull request checkout.
const SELECTION_STEPS = {
  "test.yml": ["Classify Go relevance"],
  "check_non_go.yml": ["Find changed non-Go files"],
  "smoke.yml": ["Select suites using the local agent validation contract"],
};

// Selector paths that, when reached without the $TRUSTED_BASE prefix, come from
// the pull request checkout.
const PULL_REQUEST_SELECTOR =
  /(^|[^/$\w])scripts\/(go_ci_relevance\.sh|go_ci_evidence\.sh|changed_non_go_files\.sh|agent_checks\.py)/;

function readWorkflow(name) {
  // Normalize CRLF so the assertions do not depend on the checkout's EOL style.
  return readFileSync(new URL(name, workflowsDir), "utf8").replace(/\r\n/g, "\n");
}

function indentOf(line) {
  return line.match(/^ */)[0].length;
}

// Returns the full text of a named step (its `env`, `run` and any other keys).
function stepText(workflow, name) {
  const lines = workflow.split("\n");
  const start = lines.findIndex((line) => line.trim() === `- name: ${name}`);
  assert.notEqual(start, -1, `workflow has no step named ${JSON.stringify(name)}`);
  const stepIndent = indentOf(lines[start]);
  let end = start + 1;
  for (; end < lines.length; end += 1) {
    const line = lines[end];
    if (line.trim() === "") continue;
    if (indentOf(line) <= stepIndent && line.trim().startsWith("- ")) break;
  }
  return lines.slice(start, end).join("\n");
}

// Returns the body of a named step's `run: |` block.
function stepBody(workflow, name) {
  const step = stepText(workflow, name).split("\n");
  const runIndex = step.findIndex((line) => /^\s*run:\s*\|?\s*$/.test(line));
  assert.notEqual(runIndex, -1, `step ${JSON.stringify(name)} has no block run command`);
  const stepIndent = indentOf(step[0]);
  const runIndent = indentOf(step[runIndex]);
  const body = [];
  for (const line of step.slice(runIndex + 1)) {
    if (line.trim() === "") {
      body.push("");
      continue;
    }
    if (indentOf(line) <= stepIndent) break;
    body.push(line.slice(runIndent + 2));
  }
  return body.join("\n");
}

test("every workflow stages selectors from a trusted base revision first", () => {
  for (const [name, selectors] of Object.entries(SELECTORS)) {
    const workflow = readWorkflow(name);
    assert.match(
      workflow,
      /name: Stage selectors from the base revision/,
      `${name}: no trusted-base staging step`,
    );
    // The base SHA comes from the event context; the run body reads it from the
    // step's own env, so match the whole step.
    const stageStep = stepText(workflow, "Stage selectors from the base revision");
    assert.match(
      stageStep,
      /git worktree add/,
      `${name}: staging does not materialize the base revision from git`,
    );
    assert.match(
      stageStep,
      /github\.event\.pull_request\.base\.sha/,
      `${name}: staging is not keyed on the pull request base revision`,
    );
    for (const selector of selectors) {
      assert.ok(
        workflow.includes(selector),
        `${name}: never references expected trusted selector ${selector}`,
      );
    }
  }
});

test("no selection step runs a selector from the pull request checkout", () => {
  for (const [name, steps] of Object.entries(SELECTION_STEPS)) {
    const workflow = readWorkflow(name);
    for (const step of steps) {
      const body = stepBody(workflow, step);
      // A bare `scripts/...` path means the working tree (the pull request). The
      // trusted copy is reached through $TRUSTED_BASE instead.
      assert.doesNotMatch(
        body,
        PULL_REQUEST_SELECTOR,
        `${name} :: ${step}: runs a selector from the pull request checkout`,
      );
      assert.match(
        body,
        /TRUSTED_BASE/,
        `${name} :: ${step}: does not consult the trusted base`,
      );
    }
  }
});

test("a missing trusted selector gates the gated checks ON", () => {
  const goStep = stepBody(readWorkflow("test.yml"), "Classify Go relevance");
  assert.match(goStep, /go_changed=true/, "test.yml: no fail-closed default for Go relevance");

  const nonGo = stepBody(readWorkflow("check_non_go.yml"), "Find changed non-Go files");
  for (const output of [
    "typescript_frontend=true",
    "typescript_pi=true",
    "shell=true",
    "python=true",
  ]) {
    assert.ok(
      nonGo.includes(output),
      `check_non_go.yml: fail-closed path does not set ${output}`,
    );
  }

  const smoke = stepBody(
    readWorkflow("smoke.yml"),
    "Select suites using the local agent validation contract",
  );
  assert.match(smoke, /smoke=true/, "smoke.yml: no fail-closed default for smoke selection");
});

test("selector regression tests run from the trusted base, not the gated job", () => {
  const testWorkflow = readWorkflow("test.yml");
  // The gated go-static-checks job must not run the relevance test itself.
  assert.doesNotMatch(
    testWorkflow,
    /- name: Test the Go CI relevance classifier\n/,
    "test.yml: selector test still runs its own step instead of the trusted copy",
  );
  const trustedTests = stepBody(
    testWorkflow,
    "Test the Go CI relevance and evidence classifiers",
  );
  assert.match(trustedTests, /TRUSTED_BASE/);
  assert.match(trustedTests, /go_ci_relevance_test\.sh/);
  assert.match(trustedTests, /go_ci_evidence_test\.sh/);
});
