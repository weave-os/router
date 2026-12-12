import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";

// Windows can hold a directory open briefly after a child exits (git keeps a
// handle on the scratch repo), so a strict remove races. Best-effort cleanup
// keeps the test focused on the invariant it pins.
function removeQuietly(path) {
  try {
    rmSync(path, { recursive: true, force: true, maxRetries: 5, retryDelay: 50 });
  } catch {
    // A leftover temp directory is not a test failure.
  }
}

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
    "scripts/go_ci_evidence.sh",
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

const SELECTOR_NAMES =
  "(go_ci_relevance\\.sh|go_ci_evidence\\.sh|changed_non_go_files\\.sh|agent_checks\\.py)";

// Any `scripts/<selector>` occurrence that is not rooted at the trusted base.
// Stripping the trusted references first is what makes `./scripts/...`,
// `$GITHUB_WORKSPACE/scripts/...` and a bare `scripts/...` all count as the
// pull request checkout.
const TRUSTED_REFERENCE = new RegExp(`"?\\$\\{?TRUSTED_BASE\\}?/scripts/${SELECTOR_NAMES}`, "g");
const ANY_SELECTOR = new RegExp(`scripts/${SELECTOR_NAMES}`);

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

// Returns a named step's run command, whether written as a `run: |` block or as
// an inline `run: <command>` scalar.
function stepBody(workflow, name) {
  const step = stepText(workflow, name).split("\n");
  const runIndex = step.findIndex((line) => /^\s*run:/.test(line));
  assert.notEqual(runIndex, -1, `step ${JSON.stringify(name)} has no run command`);
  const inline = step[runIndex].replace(/^\s*run:\s*/, "");
  if (inline !== "" && inline !== "|" && inline !== ">") return inline;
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

// Returns the substring of a step body between an `if [ -z "$TRUSTED_BASE" ]`
// (or a supplied opener) and its terminating `exit 0`, so fail-closed
// assertions cannot be satisfied by a different branch of the same step.
function failClosedBranch(body, opener = 'if [ -z "$TRUSTED_BASE" ]') {
  const start = body.indexOf(opener);
  assert.notEqual(start, -1, `no fail-closed branch (${opener})`);
  const end = body.indexOf("exit 0", start);
  assert.notEqual(end, -1, "fail-closed branch does not exit");
  return body.slice(start, end);
}

// Runs a step body in a scratch git checkout, exactly as the runner would, with
// an empty trusted base and no untrusted selector present. Returns the exit
// status, stderr and the parsed GitHub output.
function runStepInScratchRepo(body, env = {}) {
  const scratch = mkdtempSync(join(tmpdir(), "trusted-selectors-"));
  const output = join(scratch, "github_output");
  try {
    spawnSync("git", ["init", "--quiet"], { cwd: scratch });
    const result = spawnSync("bash", ["-e", "-c", body], {
      encoding: "utf8",
      cwd: scratch,
      env: { ...process.env, RUNNER_TEMP: scratch, GITHUB_OUTPUT: output, ...env },
    });
    let outputs = "";
    try {
      outputs = readFileSync(output, "utf8");
    } catch {
      outputs = "";
    }
    return { scratch, status: result.status, error: result.error, stderr: result.stderr, outputs };
  } catch (error) {
    removeQuietly(scratch);
    throw error;
  }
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
      // Strip trusted references, then reject any remaining selector path:
      // `scripts/x`, `./scripts/x`, `"$GITHUB_WORKSPACE/scripts/x"`, etc.
      const unreferenced = body.replaceAll(TRUSTED_REFERENCE, "<trusted>");
      const offender = unreferenced.match(ANY_SELECTOR);
      assert.equal(
        offender,
        null,
        `${name} :: ${step}: runs a selector from the pull request checkout (${offender?.[0]})`,
      );
      assert.match(body, /TRUSTED_BASE/, `${name} :: ${step}: does not consult the trusted base`);
    }
  }
});

test("the non-Go fail-closed path enables every check with usable file lists", () => {
  const body = stepBody(readWorkflow("check_non_go.yml"), "Find changed non-Go files");
  const run = runStepInScratchRepo(body, {
    TRUSTED_BASE: "",
    BASE_SHA: "0".repeat(40),
    HEAD_SHA: "0".repeat(40),
  });
  try {
    assert.ifError(run.error);
    assert.equal(run.status, 0, `fail-closed step exited ${run.status}: ${run.stderr}`);
    for (const output of [
      "typescript_frontend=true",
      "typescript_pi=true",
      "shell=true",
      "python=true",
    ]) {
      assert.match(
        run.outputs,
        new RegExp(`^${output.replace(/[.]/g, "\\.")}$`, "m"),
        `fail-closed path does not set ${output}`,
      );
    }
    // ShellCheck and Ruff only run when shell/python are true, and both read the
    // lists by redirect. If the lists do not exist those steps die on the
    // redirect instead of linting. Run the real step bodies (not a copy) with
    // the linter binaries stubbed, so the test exercises what CI runs.
    const workflow = readWorkflow("check_non_go.yml");
    const consumers = [
      { step: "ShellCheck changed scripts", bin: "shellcheck-v0.10.0/shellcheck" },
      { step: "Ruff changed Python", bin: "ruff-x86_64-unknown-linux-gnu/ruff" },
    ];
    for (const { step, bin } of consumers) {
      const body = stepBody(workflow, step);
      const stubDir = join(run.scratch, dirname(bin));
      mkdirSync(stubDir, { recursive: true });
      const stub = join(run.scratch, bin);
      writeFileSync(stub, "#!/usr/bin/env bash\nexit 0\n");
      chmodSync(stub, 0o755);
      const consumer = spawnSync("bash", ["-e", "-c", body], {
        encoding: "utf8",
        env: { ...process.env, RUNNER_TEMP: run.scratch },
      });
      assert.equal(
        consumer.status,
        0,
        `${step} failed on the fail-closed lists: ${consumer.stderr}`,
      );
    }
  } finally {
    removeQuietly(run.scratch);
  }
});

test("the smoke fail-closed branch selects smoke", () => {
  const body = stepBody(
    readWorkflow("smoke.yml"),
    "Select suites using the local agent validation contract",
  );
  // `smoke=true` also appears in the workflow_dispatch branch, so scope the
  // match to the fail-closed branch or the assertion would survive its removal.
  assert.match(
    failClosedBranch(body),
    /smoke=true/,
    "smoke.yml: fail-closed branch does not select smoke",
  );
});

test("the Go fail-closed branch gates the checks ON", () => {
  const body = stepBody(readWorkflow("test.yml"), "Classify Go relevance");
  assert.match(
    failClosedBranch(body),
    /go_changed=true/,
    "test.yml: fail-closed branch does not gate Go checks ON",
  );
});

test("selector tests run both the proposed and the trusted copy", () => {
  const testWorkflow = readWorkflow("test.yml");
  // The proposed selector is exercised in the gated lane (so a selector edit is
  // tested against itself), and the trusted copy in the always-on lane.
  const proposed = stepBody(testWorkflow, "Test the proposed Go CI relevance classifier");
  assert.match(proposed, /^\s*bash scripts\/go_ci_relevance_test\.sh\s*$/m);
  const trusted = stepBody(
    testWorkflow,
    "Test the trusted Go CI relevance and evidence classifiers",
  );
  assert.match(trusted, /TRUSTED_BASE/);
  assert.match(trusted, /go_ci_relevance_test\.sh/);
  assert.match(trusted, /go_ci_evidence_test\.sh/);
});

test("a component-filter edit cannot skip its own lane", () => {
  // The paths-filter definitions live in the pull request's workflow file, so a
  // trusted git-based check must force every component lane ON when any
  // workflow file changes.
  const workflow = readWorkflow("test.yml");
  assert.match(
    workflow,
    /name: Detect workflow-file changes from the event SHAs/,
    "test.yml: no trusted workflow-file change detector",
  );
  for (const lane of ["statusline", "installer", "hmm", "task-domain"]) {
    assert.match(
      workflow,
      new RegExp(`^ {6}${lane}: \\$\\{\\{ steps\\.workflows-changed\\.outputs\\.changed == 'true' \\|\\| steps\\.filter\\.outputs\\.${lane} \\}\\}$`, "m"),
      `test.yml: ${lane} output is not forced ON by a workflow-file change`,
    );
  }
});

test("a gating job never runs the pull request copy of a selector before it decides", () => {
  // Within a job that produces gating outputs, a pull request test that runs
  // first could export GITHUB_ENV/PATH that the trusted `bash`/`git` calls then
  // inherit. The proposed test may only run after the decision is recorded.
  const nonGo = readWorkflow("check_non_go.yml");
  const decisionAt = nonGo.indexOf("- name: Find changed non-Go files");
  const proposedAt = nonGo.indexOf("- name: Test the proposed changed non-Go file discovery");
  assert.notEqual(decisionAt, -1, "check_non_go.yml: no classification step");
  assert.notEqual(proposedAt, -1, "check_non_go.yml: no proposed selector test");
  assert.ok(
    proposedAt > decisionAt,
    "check_non_go.yml: the proposed selector test runs before the trusted decision",
  );

  // The smoke selection job feeds needs.changes.outputs.smoke, so no smoke
  // unittest may run there against the pull request checkout. In that job the
  // only permitted run is the trusted copy, which is reached through
  // $TRUSTED_BASE. The proposed copy lives in the `smoke` job instead, where a
  // failure fails a visible check rather than skipping it.
  const smoke = readWorkflow("smoke.yml");
  const changesJob = smoke.slice(
    smoke.indexOf("\n  changes:"),
    smoke.indexOf("\n  smoke:"),
  );
  const smokeJob = smoke.slice(smoke.indexOf("\n  smoke:"));
  // Match any spelling of "run the smoke orchestration tests": `python3` or
  // `python`, `-s scripts/smoke` or `-s ./scripts/smoke`, any spacing. Only the
  // invocation's path matters, and the trusted run is the one reached through
  // $TRUSTED_BASE.
  const smokeUnittest = /unittest\s+discover\s.*scripts\/smoke/;
  for (const line of changesJob.split("\n")) {
    if (!smokeUnittest.test(line)) continue;
    assert.match(
      line,
      /\$TRUSTED_BASE/,
      `smoke.yml: the changes job runs a smoke unittest off the pull request checkout: ${line.trim()}`,
    );
  }
  assert.match(
    smokeJob,
    smokeUnittest,
    "smoke.yml: the proposed smoke tests never run in the smoke job",
  );
  assert.match(
    stepBody(smoke, "Select suites using the local agent validation contract"),
    /TRUSTED_BASE/,
    "smoke.yml: selection does not use the trusted base",
  );
});

test("the workflow-file detector fails closed on a diff error", () => {
  // A git diff failure must not be read as "no workflow change", or the lanes
  // fall back to the pull request's own filters (fail open).
  const body = stepBody(readWorkflow("test.yml"), "Detect workflow-file changes from the event SHAs");
  // An unreadable revision makes any git diff in this scratch repo fail.
  const run = runStepInScratchRepo(body, {
    BASE_SHA: "f".repeat(40),
    HEAD_SHA: "f".repeat(40),
  });
  try {
    assert.ifError(run.error);
    assert.equal(run.status, 0, `detector exited ${run.status}: ${run.stderr}`);
    assert.match(
      run.outputs,
      /^changed=true$/m,
      "detector did not force the lanes ON when the diff failed",
    );
  } finally {
    removeQuietly(run.scratch);
  }
});
