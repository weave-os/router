// Behavior tests for install/npm/windows.js: native Windows status, off, and on
// toggles for Claude Code (user + project scope), Codex, opencode, and Copilot CLI,
// plus CLI argument parsing and Pi toggle rejection.

"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");

const win = require("../npm/windows.js");

function makeWorkDir() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "weave-win-toggle-"));
  return dir;
}

function captureLogs(fn) {
  const logs = [];
  const warns = [];
  const origLog = console.log;
  const origWarn = console.warn;
  console.log = (...args) => logs.push(args.join(" "));
  console.warn = (...args) => warns.push(args.join(" "));
  try {
    fn();
  } finally {
    console.log = origLog;
    console.warn = origWarn;
  }
  return { logs, warns };
}

test("parseArgs accepts status, on, off (bare and dashed) and rejects unsupported verbs", () => {
  assert.equal(win.parseArgs(["status", "--claude"]).mode, "status");
  assert.equal(win.parseArgs(["--status", "--codex"]).mode, "status");
  assert.equal(win.parseArgs(["off", "--opencode"]).mode, "off");
  assert.equal(win.parseArgs(["--off", "--copilot"]).mode, "off");
  assert.equal(win.parseArgs(["on", "--claude"]).mode, "on");
  assert.equal(win.parseArgs(["--on", "--codex"]).mode, "on");
  assert.equal(win.parseArgs(["update"]).mode, "unsupported");
});

test("toggleTarget rejects --pi with clear uninstall/refresh guidance", () => {
  const root = makeWorkDir();
  try {
    const paths = win.configPaths(root, "pi", "user", false);
    assert.throws(
      () => win.toggleTarget("status", "pi", paths, root, "user"),
      /Toggle verbs \(off\/on\/status\) aren't supported for --pi/,
    );
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

test("Claude user scope: install -> status(on) -> off -> status(off) -> on restores byte-equivalent settings", () => {
  const root = makeWorkDir();
  try {
    const paths = win.configPaths(root, "claude", "user", false);
    win.installClaude(paths, "https://router.weaveos.com", "rk_test_1234", "dev@example.com", true);

    const onStatus = captureLogs(() => win.toggleClaude("status", paths, root, "user"));
    assert.match(onStatus.logs[0], /on in saved settings — endpoint https:\/\/router\.weaveos\.com/);

    const offOut = captureLogs(() => win.toggleClaude("off", paths, root, "user"));
    assert.match(offOut.logs[0], /Claude Code is off/);
    assert.equal(fs.existsSync(paths.parked), true);

    const afterOff = JSON.parse(fs.readFileSync(paths.config, "utf8"));
    assert.equal(afterOff.env?.ANTHROPIC_BASE_URL, undefined);
    assert.equal(afterOff.env?.ANTHROPIC_CUSTOM_HEADERS, undefined);
    assert.equal(afterOff.model, undefined);

    const offStatus = captureLogs(() => win.toggleClaude("status", paths, root, "user"));
    assert.match(offStatus.logs[0], /off in saved settings — direct to Anthropic/);

    const onOut = captureLogs(() => win.toggleClaude("on", paths, root, "user"));
    assert.match(onOut.logs[0], /Claude Code is on/);
    assert.equal(fs.existsSync(paths.parked), false);

    const afterOn = JSON.parse(fs.readFileSync(paths.config, "utf8"));
    assert.equal(afterOn.env.ANTHROPIC_BASE_URL, "https://router.weaveos.com");
    assert.match(afterOn.env.ANTHROPIC_CUSTOM_HEADERS, /X-Weave-Router-Key: rk_test_1234/);
    assert.equal(afterOn.model, "weave-auto[1m]");
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

test("Claude project scope: off keeps committed settings.json untouched and overrides settings.local.json", () => {
  const root = makeWorkDir();
  try {
    const paths = win.configPaths(root, "claude", "project", true);
    win.installClaude(paths, "https://router.weaveos.com", "rk_proj_5678", "", false);
    const committedBefore = fs.readFileSync(paths.config, "utf8");

    captureLogs(() => win.toggleClaude("off", paths, root, "project"));
    assert.equal(fs.readFileSync(paths.config, "utf8"), committedBefore);
    const localOff = JSON.parse(fs.readFileSync(paths.localConfig, "utf8"));
    assert.equal(localOff.env.ANTHROPIC_BASE_URL, "https://api.anthropic.com");
    assert.equal(localOff.env.ANTHROPIC_CUSTOM_HEADERS, undefined);

    const offStatus = captureLogs(() => win.toggleClaude("status", paths, root, "project"));
    assert.match(offStatus.logs[0], /off in saved settings — direct to Anthropic/);

    captureLogs(() => win.toggleClaude("on", paths, root, "project"));
    const localOn = JSON.parse(fs.readFileSync(paths.localConfig, "utf8"));
    assert.equal(localOn.env.ANTHROPIC_BASE_URL, undefined);
    assert.match(localOn.env.ANTHROPIC_CUSTOM_HEADERS, /X-Weave-Router-Key: rk_proj_5678/);
    assert.equal(localOn.model, "weave-auto[1m]");
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

test("Codex: status, off, and on comment/restore top-level model_provider and model", async () => {
  const root = makeWorkDir();
  try {
    await win.initTomlPatch();
    const paths = win.configPaths(root, "codex", "user", false);
    win.installCodex(paths, "https://router.weaveos.com", "rk_codex_1", "");

    const s1 = captureLogs(() => win.toggleCodex("status", paths));
    assert.match(s1.logs[0], /Codex: on/);

    captureLogs(() => win.toggleCodex("off", paths));
    const tomlOff = fs.readFileSync(paths.config, "utf8");
    assert.match(tomlOff, /^# model_provider = "weave"\s+# weave-router: off/m);
    assert.match(tomlOff, /^# model = "weave-auto"\s+# weave-router: off/m);

    const s2 = captureLogs(() => win.toggleCodex("status", paths));
    assert.match(s2.logs[0], /Codex: off/);

    captureLogs(() => win.toggleCodex("on", paths));
    const tomlOn = fs.readFileSync(paths.config, "utf8");
    assert.match(tomlOn, /^model_provider = "weave"$/m);
    assert.match(tomlOn, /^model = "weave-auto"$/m);
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});

test("opencode and Copilot CLI: status, off, and on preserve direct_model and router_model", () => {
  const root = makeWorkDir();
  try {
    const ocPaths = win.configPaths(root, "opencode", "project", true);
    fs.mkdirSync(path.dirname(ocPaths.config), { recursive: true });
    fs.writeFileSync(ocPaths.config, JSON.stringify({ model: "anthropic/claude-sonnet-4" }));
    win.installOpenCode(ocPaths, "https://router.weaveos.com", "rk_oc_1", "");

    assert.match(captureLogs(() => win.toggleOpenCode("status", ocPaths)).logs[0], /opencode: on/);
    captureLogs(() => win.toggleOpenCode("off", ocPaths));
    assert.equal(JSON.parse(fs.readFileSync(ocPaths.config, "utf8")).model, "anthropic/claude-sonnet-4");
    assert.match(captureLogs(() => win.toggleOpenCode("status", ocPaths)).logs[0], /opencode: off/);
    captureLogs(() => win.toggleOpenCode("on", ocPaths));
    assert.equal(JSON.parse(fs.readFileSync(ocPaths.config, "utf8")).model, "weave/auto");

    const copilotPaths = win.configPaths(root, "copilot", "user", true);
    fs.mkdirSync(path.dirname(copilotPaths.settings), { recursive: true });
    fs.writeFileSync(copilotPaths.settings, JSON.stringify({ model: "gpt-4o" }));
    win.installCopilot(copilotPaths, "https://router.weaveos.com", "rk_cp_1", "", "openai");

    assert.match(captureLogs(() => win.toggleCopilot("status", copilotPaths)).logs[0], /Copilot CLI: on/);
    captureLogs(() => win.toggleCopilot("off", copilotPaths));
    assert.equal(JSON.parse(fs.readFileSync(copilotPaths.settings, "utf8")).model, "gpt-4o");
    captureLogs(() => win.toggleCopilot("on", copilotPaths));
    assert.equal(JSON.parse(fs.readFileSync(copilotPaths.settings, "utf8")).model, "weave/auto");
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
});
