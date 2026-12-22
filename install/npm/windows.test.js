const assert = require("node:assert/strict");
const { execFile, execFileSync } = require("node:child_process");
const fs = require("node:fs");
const http = require("node:http");
const os = require("node:os");
const path = require("node:path");
const vm = require("node:vm");
const TOML = require("smol-toml");
const { after, before, test } = require("node:test");
const { promisify } = require("node:util");
const runFile = promisify(execFile);

const temporaryHome = fs.mkdtempSync(path.join(os.tmpdir(), "weave-router-windows-"));
const packageDirectory = __dirname;
let baseUrl;
const server = http.createServer((request, response) => {
  const keyIsAccepted = request.headers["x-weave-router-key"] !== "rk_rejected";
  const routerIsDown = request.url.startsWith("/down/");
  const routerRedirects = request.url.startsWith("/redirect/");
  const hideWeaveAuto = request.url.startsWith("/hide-weave-auto/");
  const route = request.url.replace(/^\/(down|hide-weave-auto|redirect)/, "");
  if (routerRedirects) { response.writeHead(302, { Location: "/landing" }); response.end("{}"); return; }
  if (route === "/validate" && !keyIsAccepted) response.writeHead(401);
  else if (route === "/v1/display-settings") {
    response.writeHead(200, { "Content-Type": "application/json" });
    response.end(JSON.stringify({ hide_weave_auto: hideWeaveAuto }));
    return;
  } else response.writeHead((route === "/health" && !routerIsDown) || route === "/validate" || route === "/landing" ? 200 : 404);
  response.end("{}");
});

server.listen(0, "127.0.0.1");
before(async () => {
  await new Promise((resolve) => server.once("listening", resolve));
  baseUrl = `http://127.0.0.1:${server.address().port}`;
});
after(() => {
  server.closeAllConnections();
  server.close();
  fs.rmSync(temporaryHome, { recursive: true, force: true });
});

async function runInstaller(...args) {
  return runInstallerAt(temporaryHome, args);
}

async function runInstallerAt(home, args, { cwd, envOverrides = {} } = {}) {
  const processResult = await runFile(process.execPath, [path.join(packageDirectory, "windows.js"), ...args], {
    cwd,
    env: {
      ...process.env,
      USERPROFILE: home,
      XDG_CONFIG_HOME: path.join(home, ".config"),
      WEAVE_ROUTER_KEY: "rk_test_native_windows",
      ...envOverrides,
    },
  });
  return processResult.stdout;
}

test("the native installer writes each client's config and keeps existing settings", async () => {
  const claudeSettings = path.join(temporaryHome, ".claude", "settings.json");
  fs.mkdirSync(path.dirname(claudeSettings), { recursive: true });
  fs.writeFileSync(claudeSettings, JSON.stringify({ env: { KEEP_ME: "yes", ANTHROPIC_BASE_URL: "https://api.anthropic.com", ANTHROPIC_CUSTOM_HEADERS: "X-Custom: keep\nX-App: custom-client", ENABLE_TOOL_SEARCH: "false" }, attribution: { commit: "original commit", custom: "keep" }, custom: true }));
  const codexConfigPath = path.join(temporaryHome, ".codex", "config.toml");
  fs.mkdirSync(path.dirname(codexConfigPath), { recursive: true });
  fs.writeFileSync(codexConfigPath, '# Keep my preferences\nmodel = "gpt-4.1"\nmodel_provider = "openai" # Original provider\n[profiles.work]\nmodel_provider = "openai"\ninstructions = """\n[not_a_table]\nkeep this text\n"""\n[model_providers.openai]\nname = "OpenAI"\n');
  const openCodeConfigPath = path.join(temporaryHome, ".config", "opencode", "opencode.json");
  fs.mkdirSync(path.dirname(openCodeConfigPath), { recursive: true });
  fs.writeFileSync(openCodeConfigPath, JSON.stringify({ model: "openai/gpt-4.1", custom: "keep" }));
  const piSettingsPath = path.join(temporaryHome, ".pi", "agent", "settings.json");
  fs.mkdirSync(path.dirname(piSettingsPath), { recursive: true });
  fs.writeFileSync(piSettingsPath, JSON.stringify({ defaultProvider: "anthropic", defaultModel: "user-model", packages: ["npm:user-package"] }));

  for (const target of ["claude", "codex", "opencode", "pi"]) {
    await runInstaller(`--${target}`, "--non-interactive", "--base-url", baseUrl);
  }

  const claude = JSON.parse(fs.readFileSync(claudeSettings, "utf8"));
  assert.equal(claude.env.KEEP_ME, "yes");
  assert.equal(claude.env.ANTHROPIC_BASE_URL, baseUrl);
  assert.match(claude.env.ANTHROPIC_CUSTOM_HEADERS, /rk_test_native_windows/);
  assert.match(claude.env.ANTHROPIC_CUSTOM_HEADERS, /X-Custom: keep/);
  assert.match(claude.env.ANTHROPIC_CUSTOM_HEADERS, /^X-Weave-Model-Passthrough: 1$/m);
  assert.equal(claude.model, "weave-auto[1m]");
  assert.equal(claude.modelPicker.options[0].model, "weave-auto[1m]");
  assert.deepEqual(claude.attribution, { commit: "original commit", custom: "keep" });
  const codexConfig = fs.readFileSync(path.join(temporaryHome, ".codex", "config.toml"), "utf8");
  assert.match(codexConfig, /model = "weave-auto"/);
  assert.match(codexConfig, /model_provider = "weave"/);
  assert.equal(TOML.parse(codexConfig).model_providers.weave.model_catalog_url, `${baseUrl}/v1/codex/models`);
  assert.equal(TOML.parse(codexConfig).model_providers.weave.http_headers["X-Weave-Model-Passthrough"], "1");
  assert.equal(TOML.parse(codexConfig).model_providers.weave.http_headers["X-Weave-Codex-Model-Catalog"], "1");
  assert.equal(TOML.parse(codexConfig).profiles.work.model_provider, "openai");
  await runInstaller("--codex", "--non-interactive", "--base-url", baseUrl, "--email", "user@example.com");
  const reinstalledCodex = TOML.parse(fs.readFileSync(codexConfigPath, "utf8"));
  assert.equal(reinstalledCodex.model, "weave-auto");
  assert.equal(reinstalledCodex.profiles.work.instructions, "[not_a_table]\nkeep this text\n");
  assert.equal(reinstalledCodex.model_providers.weave.http_headers["X-Weave-User-Email"], "user@example.com");
  assert.equal(JSON.parse(fs.readFileSync(path.join(temporaryHome, ".config", "opencode", "opencode.json"), "utf8")).model, "weave/auto");
  const piModels = JSON.parse(fs.readFileSync(path.join(temporaryHome, ".pi", "agent", "models.json"), "utf8"));
  assert.equal(piModels.providers.weave.baseUrl, baseUrl);
  assert.deepEqual(piModels.providers.weave.models.map((model) => [model.id, model.name]), [["auto", "Weave Router"]]);
  const piSettings = JSON.parse(fs.readFileSync(path.join(temporaryHome, ".pi", "agent", "settings.json"), "utf8"));
  assert.equal(piSettings.defaultProvider, "weave");
  assert.equal(piSettings.defaultModel, "auto");
});

test("native uninstall removes the managed Claude routing variables", async () => {
  await runInstaller("--uninstall", "--claude");
  const claude = JSON.parse(fs.readFileSync(path.join(temporaryHome, ".claude", "settings.json"), "utf8"));
  assert.equal(claude.env.KEEP_ME, "yes");
  assert.equal(claude.env.ANTHROPIC_BASE_URL, "https://api.anthropic.com");
  assert.equal(claude.env.ANTHROPIC_CUSTOM_HEADERS, "X-Custom: keep\nX-App: custom-client");
  assert.equal(claude.env.ENABLE_TOOL_SEARCH, "false");
  assert.equal(claude.env.CLAUDE_CODE_AUTO_MODE_SERVER, undefined);
  assert.equal(claude.attribution.commit, "original commit");
  assert.equal(claude.attribution.custom, "keep");
  assert.equal(claude.custom, true);
  assert.equal(claude.model, undefined);
  assert.equal(claude.modelPicker, undefined);
});

test("Codex moves a pre-passthrough model to Weave Auto once, then keeps the user's pick through reinstall and uninstall", async () => {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), "weave-router-codex-model-"));
  try {
    const configPath = path.join(home, ".codex", "config.toml");
    fs.mkdirSync(path.dirname(configPath), { recursive: true });
    fs.writeFileSync(configPath, 'model = "gpt-6-astra"\n');
    await runInstallerAt(home, ["--codex", "--non-interactive", "--base-url", baseUrl]);
    assert.equal(TOML.parse(fs.readFileSync(configPath, "utf8")).model, "weave-auto");
    fs.writeFileSync(configPath, fs.readFileSync(configPath, "utf8").replace('model = "weave-auto"', 'model = "gpt-6.3-astra"'));
    await runInstallerAt(home, ["--codex", "--non-interactive", "--base-url", baseUrl]);
    assert.equal(TOML.parse(fs.readFileSync(configPath, "utf8")).model, "gpt-6.3-astra");
    await runInstallerAt(home, ["--uninstall", "--codex"]);
    assert.equal(TOML.parse(fs.readFileSync(configPath, "utf8")).model, "gpt-6.3-astra");
  } finally {
    fs.rmSync(home, { recursive: true, force: true });
  }
});

test("Claude moves a pre-passthrough model to Weave Auto once, then keeps the user's pick", async () => {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), "weave-router-claude-model-"));
  try {
    const settingsPath = path.join(home, ".claude", "settings.json");
    fs.mkdirSync(path.dirname(settingsPath), { recursive: true });
    fs.writeFileSync(settingsPath, JSON.stringify({ model: "opus", modelPicker: { options: [{ model: "my-model" }] } }));
    await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
    const rolledOver = JSON.parse(fs.readFileSync(settingsPath, "utf8"));
    assert.equal(rolledOver.model, "weave-auto[1m]");
    fs.writeFileSync(settingsPath, JSON.stringify({ ...rolledOver, model: "opus" }));
    await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
    const installed = JSON.parse(fs.readFileSync(settingsPath, "utf8"));
    assert.equal(installed.model, "opus");
    assert.deepEqual(installed.modelPicker.options.map((option) => option.model), ["weave-auto[1m]", "my-model"]);
    await runInstallerAt(home, ["--uninstall", "--claude"]);
    assert.deepEqual(JSON.parse(fs.readFileSync(settingsPath, "utf8")).modelPicker, { options: [{ model: "my-model" }] });
  } finally {
    fs.rmSync(home, { recursive: true, force: true });
  }
});

test("native uninstall removes Codex, OpenCode, and pi router settings", async () => {
  await runInstaller("--uninstall", "--codex");
  await runInstaller("--uninstall", "--opencode");
  await runInstaller("--uninstall", "--pi");

  const codexConfig = fs.readFileSync(path.join(temporaryHome, ".codex", "config.toml"), "utf8");
  assert.doesNotMatch(codexConfig, /model_providers\.weave|model_provider = "weave"/);
  assert.equal(TOML.parse(codexConfig).profiles.work.model_provider, "openai");
  assert.equal(TOML.parse(codexConfig).model, "gpt-4.1");
  assert.equal(TOML.parse(codexConfig).model_provider, "openai");
  assert.match(codexConfig, /# Keep my preferences/);
  assert.match(codexConfig, /# Original provider/);
  const openCodeConfig = JSON.parse(fs.readFileSync(path.join(temporaryHome, ".config", "opencode", "opencode.json"), "utf8"));
  assert.equal(openCodeConfig.provider.weave, undefined);
  assert.equal(openCodeConfig.model, "openai/gpt-4.1");
  assert.equal(openCodeConfig.custom, "keep");
  const piModels = JSON.parse(fs.readFileSync(path.join(temporaryHome, ".pi", "agent", "models.json"), "utf8"));
  assert.equal(piModels.providers.weave, undefined);
  const piSettings = JSON.parse(fs.readFileSync(path.join(temporaryHome, ".pi", "agent", "settings.json"), "utf8"));
  assert.equal(piSettings.defaultProvider, "anthropic");
  assert.equal(piSettings.defaultModel, "user-model");
  assert.deepEqual(piSettings.packages, ["npm:user-package"]);
});

test("native Copilot install adds weave/auto beside existing providers and uninstall restores the default", async () => {
  const home = path.join(temporaryHome, "copilot-home");
  const copilotDirectory = path.join(home, ".copilot");
  fs.mkdirSync(copilotDirectory, { recursive: true });
  fs.writeFileSync(path.join(copilotDirectory, "providers.json"), JSON.stringify({ providers: [{ name: "ollama", type: "openai", baseUrl: "http://localhost:11434/v1" }], models: [{ id: "qwen", provider: "ollama" }] }));
  fs.writeFileSync(path.join(copilotDirectory, "settings.json"), JSON.stringify({ model: "claude-sonnet-5", banner: "never" }));
  const env = { envOverrides: { COPILOT_HOME: "" } };
  await runInstallerAt(home, ["--copilot", "--non-interactive", "--base-url", baseUrl], env);
  let providers = JSON.parse(fs.readFileSync(path.join(copilotDirectory, "providers.json"), "utf8"));
  const weave = providers.providers.find((entry) => entry.name === "weave");
  assert.equal(weave.type, "anthropic");
  assert.equal(weave.baseUrl, baseUrl);
  assert.equal(weave.headers["X-App"], "copilot");
  assert.equal(weave.apiKey, undefined);
  assert.deepEqual(providers.models.map((entry) => `${entry.provider}/${entry.id}`), ["ollama/qwen", "weave/auto"]);
  assert.equal(JSON.parse(fs.readFileSync(path.join(copilotDirectory, "settings.json"), "utf8")).model, "weave/auto");
  await runInstallerAt(home, ["--copilot", "--wire", "openai", "--non-interactive", "--base-url", baseUrl], env);
  providers = JSON.parse(fs.readFileSync(path.join(copilotDirectory, "providers.json"), "utf8"));
  assert.equal(providers.providers.find((entry) => entry.name === "weave").baseUrl, `${baseUrl}/v1`);
  assert.equal(providers.providers.filter((entry) => entry.name === "weave").length, 1);
  await runInstallerAt(home, ["--copilot", "--non-interactive", "--base-url", baseUrl], env);
  providers = JSON.parse(fs.readFileSync(path.join(copilotDirectory, "providers.json"), "utf8"));
  assert.equal(providers.providers.find((entry) => entry.name === "weave").type, "openai");
  await runInstallerAt(home, ["--uninstall", "--copilot"], env);
  providers = JSON.parse(fs.readFileSync(path.join(copilotDirectory, "providers.json"), "utf8"));
  assert.deepEqual(providers.providers.map((entry) => entry.name), ["ollama"]);
  assert.deepEqual(providers.models.map((entry) => entry.id), ["qwen"]);
  const settings = JSON.parse(fs.readFileSync(path.join(copilotDirectory, "settings.json"), "utf8"));
  assert.equal(settings.model, "claude-sonnet-5");
  assert.equal(settings.banner, "never");
  const freshHome = path.join(temporaryHome, "copilot-fresh");
  await runInstallerAt(freshHome, ["--copilot", "--non-interactive", "--base-url", baseUrl], env);
  await runInstallerAt(freshHome, ["--uninstall", "--copilot"], env);
  assert.equal(fs.existsSync(path.join(freshHome, ".copilot", "providers.json")), false);
});

test("uninstalling an absent target does not create configuration files", async () => {
  const emptyHome = path.join(temporaryHome, "empty");
  for (const target of ["claude", "codex", "opencode", "pi", "copilot", "antigravity"]) await runInstallerAt(emptyHome, ["--uninstall", `--${target}`]);
  assert.equal(fs.existsSync(emptyHome), false);
});

test("OpenCode uses its XDG home fallback even when APPDATA is set", async () => {
  const home = path.join(temporaryHome, "opencode-home");
  const appData = path.join(home, "appdata");
  await runInstallerAt(home, ["--opencode", "--non-interactive", "--base-url", baseUrl], { envOverrides: { XDG_CONFIG_HOME: "", APPDATA: appData } });
  assert.equal(fs.existsSync(path.join(home, ".config", "opencode", "opencode.json")), true);
  assert.equal(fs.existsSync(path.join(appData, "opencode", "opencode.json")), false);
});

test("project setup protects credentials and refuses already tracked credential files", async () => {
  const project = path.join(temporaryHome, "project");
  fs.mkdirSync(project);
  await runFile("git", ["init", "-q", project]);
  for (const target of ["claude", "codex", "opencode", "pi"]) await runInstallerAt(project, [`--${target}`, "--scope", "project", "--non-interactive", "--base-url", baseUrl], { cwd: project, envOverrides: { PATH: "" } });
  assert.doesNotMatch(fs.readFileSync(path.join(project, ".claude", "settings.json"), "utf8"), /rk_test_native_windows/);
  assert.match(fs.readFileSync(path.join(project, ".claude", "settings.local.json"), "utf8"), /rk_test_native_windows/);
  const untrackedFiles = (await runFile("git", ["-C", project, "ls-files", "--others", "--exclude-standard"])).stdout;
  for (const config of [".claude/settings.local.json", ".codex/config.toml", "opencode.json", ".pi/models.json"]) assert.equal(untrackedFiles.includes(config), false);
  const trackedProject = path.join(temporaryHome, "tracked-project");
  const trackedConfig = path.join(trackedProject, ".codex", "config.toml");
  fs.mkdirSync(path.dirname(trackedConfig), { recursive: true });
  fs.writeFileSync(trackedConfig, 'model = "user-model"\n');
  await runFile("git", ["init", "-q", "--separate-git-dir", path.join(temporaryHome, "tracked-metadata"), trackedProject]);
  await runFile("git", ["-C", trackedProject, "add", ".codex/config.toml"]);
  await assert.rejects(runInstallerAt(trackedProject, ["--codex", "--scope", "project", "--dir", trackedProject, "--non-interactive", "--base-url", baseUrl], { cwd: trackedProject, envOverrides: { PATH: "" } }), (error) => error.stderr.includes("already tracked"));
  assert.equal(fs.readFileSync(trackedConfig, "utf8"), 'model = "user-model"\n');
});

test("Claude migrates an untracked legacy project key but never adopts a tracked key", async () => {
  for (const tracked of [false, true]) {
    const project = path.join(temporaryHome, tracked ? "shared-key-project" : "legacy-key-project");
    const config = path.join(project, ".claude", "settings.json");
    fs.mkdirSync(path.dirname(config), { recursive: true });
    fs.writeFileSync(config, JSON.stringify({ env: { ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: rk_legacy_native" } }));
    await runFile("git", ["init", "-q", project]);
    if (tracked) await runFile("git", ["-C", project, "add", ".claude/settings.json"]);
    const installation = runInstallerAt(project, ["--claude", "--scope", "project", "--non-interactive", "--base-url", baseUrl], { cwd: project, envOverrides: { PATH: "", WEAVE_ROUTER_KEY: "" } });
    const localConfig = path.join(project, ".claude", "settings.local.json");
    if (tracked) {
      await assert.rejects(installation, (error) => error.stderr.includes("requires WEAVE_ROUTER_KEY"));
      assert.equal(fs.existsSync(localConfig), false);
    } else {
      await installation;
      assert.match(fs.readFileSync(localConfig, "utf8"), /rk_legacy_native/);
      assert.doesNotMatch(fs.readFileSync(config, "utf8"), /rk_legacy_native/);
    }
  }
});

test("the Windows wrapper bypasses WSL and forwards uninstall to the native installer", () => {
  const spawnCalls = [];
  const exitSignal = {};
  const processStub = { platform: "win32", argv: ["node", "bin.js", "--uninstall", "--claude"], execPath: "C:\\node\\node.exe", env: { PATH: "C:\\Windows\\System32" }, exit: () => { throw exitSignal; } };
  const modules = {
    "node:child_process": { spawnSync: (executable, args) => { spawnCalls.push({ executable, args }); return { status: 0, stdout: executable.endsWith("bash.exe") ? "Linux\n" : "" }; } },
    "node:fs": { readFileSync: () => '{"name":"@weave-os/router"}', existsSync: (filePath) => filePath.startsWith("C:\\package") || filePath === "C:\\Windows\\System32\\bash.exe" },
    "node:path": path.win32,
  };
  assert.throws(() => vm.runInNewContext(fs.readFileSync(path.join(packageDirectory, "bin.js"), "utf8"), { require: (module) => modules[module], __dirname: "C:\\package", process: processStub, console }), (error) => error === exitSignal);
  const nativeCall = spawnCalls.find((call) => call.executable === processStub.execPath);
  assert.deepEqual(Array.from(nativeCall.args), ["C:\\package\\windows.js", "--uninstall", "--claude"]);
  assert.equal(spawnCalls.some((call) => call.args.includes("C:\\package\\uninstall.sh")), false);
});

test("the Windows wrapper probes Git Bash without profile or BASH_ENV banners", () => {
  const spawnCalls = [];
  const exitSignal = {};
  const gitBash = "C:\\Program Files\\Git\\bin\\bash.exe";
  const processStub = { platform: "win32", argv: ["node", "bin.js", "--uninstall", "--claude"], execPath: "C:\\node\\node.exe", env: { PATH: "", BASH_ENV: "C:\\banner.bash" }, exit: () => { throw exitSignal; } };
  const modules = {
    "node:child_process": { spawnSync: (executable, args, options) => {
      spawnCalls.push({ executable, args, options });
      const probeIgnoresStartupFiles = args.includes("--noprofile") && args.includes("--norc") && options.env?.BASH_ENV === "";
      return { status: 0, stdout: probeIgnoresStartupFiles ? "MINGW64_NT\n" : "Welcome to my shell\nMINGW64_NT\n" };
    } },
    "node:fs": { readFileSync: () => '{"name":"@weave-os/router"}', existsSync: (filePath) => filePath.startsWith("C:\\package") || filePath === gitBash },
    "node:path": path.win32,
  };
  assert.throws(() => vm.runInNewContext(fs.readFileSync(path.join(packageDirectory, "bin.js"), "utf8"), { require: (module) => modules[module], __dirname: "C:\\package", process: processStub, console }), (error) => error === exitSignal);
  const installerCall = spawnCalls.find((call) => call.args.includes("C:\\package\\uninstall.sh"));
  assert.equal(installerCall.executable, gitBash);
  assert.deepEqual(Array.from(installerCall.args), ["C:\\package\\uninstall.sh", "--claude"]);
});

function readClaudeSettings(home) {
  return JSON.parse(fs.readFileSync(path.join(home, ".claude", "settings.json"), "utf8"));
}

test("Claude attribution defaults on, and --no-attribution removes only the Weave lines", async () => {
  const home = path.join(temporaryHome, "attribution-default");
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
  assert.match(readClaudeSettings(home).attribution.commit, /^Co-Authored-By: Weave Router/);

  const settingsPath = path.join(home, ".claude", "settings.json");
  const settings = readClaudeSettings(home);
  settings.attribution.custom = "keep";
  fs.writeFileSync(settingsPath, JSON.stringify(settings));
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl, "--no-attribution"]);
  assert.deepEqual(readClaudeSettings(home).attribution, { custom: "keep" });
});

test("a Claude reinstall keeps a PR attribution the user changed", async () => {
  const home = path.join(temporaryHome, "attribution-custom-pr");
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
  const settingsPath = path.join(home, ".claude", "settings.json");
  const settings = readClaudeSettings(home);
  settings.attribution.pr = "User-owned PR";
  fs.writeFileSync(settingsPath, JSON.stringify(settings));
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
  const claude = readClaudeSettings(home);
  assert.equal(claude.attribution.pr, "User-owned PR");
  assert.match(claude.attribution.commit, /^Co-Authored-By: Weave Router/);
});

const legacyPR = "🤖 Generated with [Weave Router](https://router.workweave.ai)";

function seedLegacyAttribution(home) {
  fs.mkdirSync(path.join(home, ".claude"), { recursive: true });
  fs.writeFileSync(path.join(home, ".claude", "settings.json"), JSON.stringify({ env: { ANTHROPIC_BASE_URL: "x" }, attribution: { commit: "Co-Authored-By: Weave Router <router@weaveos.com>", pr: legacyPR, custom: "keep" } }));
}

test("--no-attribution removes a PR link written before the weaveos.com move", async () => {
  const home = path.join(temporaryHome, "attribution-legacy-pr-off");
  seedLegacyAttribution(home);
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl, "--no-attribution"]);
  assert.deepEqual(readClaudeSettings(home).attribution, { custom: "keep" });
});

test("native uninstall removes a PR link written before the weaveos.com move", async () => {
  const home = path.join(temporaryHome, "attribution-legacy-pr-uninstall");
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
  const settings = readClaudeSettings(home);
  settings.attribution.pr = legacyPR;
  fs.writeFileSync(path.join(home, ".claude", "settings.json"), JSON.stringify(settings));
  await runInstallerAt(home, ["--uninstall", "--claude"]);
  assert.equal(readClaudeSettings(home).attribution, undefined);
});

test("a Claude attribution opt-out survives reinstalls without the flag", async () => {
  const home = path.join(temporaryHome, "attribution-opt-out");
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl, "--no-attribution"]);
  assert.equal(readClaudeSettings(home).attribution, undefined);
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
  const claude = readClaudeSettings(home);
  assert.equal(claude.attribution, undefined);
  assert.equal(claude.env.ANTHROPIC_BASE_URL, baseUrl);

  await runInstallerAt(home, ["--uninstall", "--claude"]);
  assert.equal(readClaudeSettings(home).attribution, undefined);
});

test("native installer rejects control characters in email headers", async () => {
  await assert.rejects(runInstaller("--codex", "--non-interactive", "--base-url", baseUrl, "--email", "user\n@example.com"), (error) => error.stderr.includes("control characters"));
});

test("project setup handles large Git indexes without listing unrelated paths", async () => {
  const project = path.join(temporaryHome, "large-project");
  fs.mkdirSync(project);
  await runFile("git", ["init", "-q", project]);
  const fixture = path.join(project, "fixture");
  fs.writeFileSync(fixture, "synthetic fixture");
  const objectId = (await runFile("git", ["-C", project, "hash-object", "-w", fixture])).stdout.trim();
  const indexEntries = Array.from({ length: 12000 }, (_, index) => `100644 ${objectId}\tfiles/${"x".repeat(100)}-${index}\n`).join("");
  execFileSync("git", ["-C", project, "update-index", "--index-info"], { input: indexEntries });
  await runInstallerAt(project, ["--codex", "--scope", "project", "--non-interactive", "--base-url", baseUrl], { cwd: project });
  assert.equal(TOML.parse(fs.readFileSync(path.join(project, ".codex", "config.toml"), "utf8")).model_provider, "weave");
});

test("a Claude upgrade drops the legacy auto-mode server opt-out", async () => {
  const home = path.join(temporaryHome, "claude-auto-mode-upgrade");
  const settingsPath = path.join(home, ".claude", "settings.json");
  fs.mkdirSync(path.dirname(settingsPath), { recursive: true });
  fs.writeFileSync(settingsPath, JSON.stringify({ env: { CLAUDE_CODE_AUTO_MODE_SERVER: "0" } }));
  fs.writeFileSync(path.join(home, ".claude", ".weave-router-state.json"), JSON.stringify({ env: { ANTHROPIC_BASE_URL: { exists: false }, ENABLE_TOOL_SEARCH: { exists: false }, CLAUDE_CODE_AUTO_MODE_SERVER: { exists: false } } }));
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
  assert.equal(JSON.parse(fs.readFileSync(settingsPath, "utf8")).env.CLAUDE_CODE_AUTO_MODE_SERVER, undefined);
});

test("a Claude upgrade drops an untracked opt-out beside the router key", async () => {
  const home = path.join(temporaryHome, "claude-auto-mode-untracked");
  const settingsPath = path.join(home, ".claude", "settings.json");
  fs.mkdirSync(path.dirname(settingsPath), { recursive: true });
  fs.writeFileSync(settingsPath, JSON.stringify({ env: { ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: old-key", CLAUDE_CODE_AUTO_MODE_SERVER: "0" } }));
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
  assert.equal(JSON.parse(fs.readFileSync(settingsPath, "utf8")).env.CLAUDE_CODE_AUTO_MODE_SERVER, undefined);
});

test("a Claude install and uninstall keep the user's own auto-mode opt-out", async () => {
  const home = path.join(temporaryHome, "claude-auto-mode-own-opt-out");
  const settingsPath = path.join(home, ".claude", "settings.json");
  fs.mkdirSync(path.dirname(settingsPath), { recursive: true });
  fs.writeFileSync(settingsPath, JSON.stringify({ env: { CLAUDE_CODE_AUTO_MODE_SERVER: "0" } }));
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
  assert.equal(JSON.parse(fs.readFileSync(settingsPath, "utf8")).env.CLAUDE_CODE_AUTO_MODE_SERVER, "0");
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
  assert.equal(JSON.parse(fs.readFileSync(settingsPath, "utf8")).env.CLAUDE_CODE_AUTO_MODE_SERVER, "0");
  await runInstallerAt(home, ["--claude", "--uninstall"]);
  assert.equal(JSON.parse(fs.readFileSync(settingsPath, "utf8")).env.CLAUDE_CODE_AUTO_MODE_SERVER, "0");
});

test("a Claude project upgrade drops a shell install's opt-out from settings.local.json", async () => {
  const project = path.join(temporaryHome, "claude-auto-mode-project");
  const localConfig = path.join(project, ".claude", "settings.local.json");
  fs.mkdirSync(path.dirname(localConfig), { recursive: true });
  await runFile("git", ["init", "-q", project]);
  fs.writeFileSync(localConfig, JSON.stringify({ env: { ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: old-key", CLAUDE_CODE_AUTO_MODE_SERVER: "0" } }));
  await runInstallerAt(project, ["--claude", "--scope", "project", "--non-interactive", "--base-url", baseUrl], { cwd: project, envOverrides: { PATH: "" } });
  assert.equal(JSON.parse(fs.readFileSync(localConfig, "utf8")).env.CLAUDE_CODE_AUTO_MODE_SERVER, undefined);
});

test("a Claude upgrade keeps a user's original opt-out restored from install state", async () => {
  const home = path.join(temporaryHome, "claude-auto-mode-tracked-own");
  const settingsPath = path.join(home, ".claude", "settings.json");
  fs.mkdirSync(path.dirname(settingsPath), { recursive: true });
  fs.writeFileSync(settingsPath, JSON.stringify({ env: { ANTHROPIC_BASE_URL: baseUrl, ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: old-key", CLAUDE_CODE_AUTO_MODE_SERVER: "0" } }));
  fs.writeFileSync(path.join(home, ".claude", ".weave-router-state.json"), JSON.stringify({ installedBaseUrl: baseUrl, env: { ANTHROPIC_BASE_URL: { exists: false }, ENABLE_TOOL_SEARCH: { exists: false }, CLAUDE_CODE_AUTO_MODE_SERVER: { exists: true, value: "0" } } }));
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
  assert.equal(JSON.parse(fs.readFileSync(settingsPath, "utf8")).env.CLAUDE_CODE_AUTO_MODE_SERVER, "0");
});

test("a Claude uninstall of a shell install drops its untracked opt-out", async () => {
  const home = path.join(temporaryHome, "claude-auto-mode-shell-uninstall");
  const settingsPath = path.join(home, ".claude", "settings.json");
  fs.mkdirSync(path.dirname(settingsPath), { recursive: true });
  fs.writeFileSync(settingsPath, JSON.stringify({ env: { ANTHROPIC_BASE_URL: baseUrl, ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: old-key", CLAUDE_CODE_AUTO_MODE_SERVER: "0" } }));
  await runInstallerAt(home, ["--claude", "--uninstall"]);
  assert.equal(JSON.parse(fs.readFileSync(settingsPath, "utf8")).env?.CLAUDE_CODE_AUTO_MODE_SERVER, undefined);
});

test("a Claude install keeps the user's own auto-mode server setting", async () => {
  const home = path.join(temporaryHome, "claude-auto-mode-user");
  const settingsPath = path.join(home, ".claude", "settings.json");
  fs.mkdirSync(path.dirname(settingsPath), { recursive: true });
  fs.writeFileSync(settingsPath, JSON.stringify({ env: { CLAUDE_CODE_AUTO_MODE_SERVER: "1" } }));
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
  assert.equal(JSON.parse(fs.readFileSync(settingsPath, "utf8")).env.CLAUDE_CODE_AUTO_MODE_SERVER, "1");
  await runInstallerAt(home, ["--claude", "--uninstall"]);
  assert.equal(JSON.parse(fs.readFileSync(settingsPath, "utf8")).env.CLAUDE_CODE_AUTO_MODE_SERVER, "1");
});

test("Codex uninstall after upgrading a stateless install removes the managed provider", async () => {
  const home = path.join(temporaryHome, "codex-upgrade");
  const config = path.join(home, ".codex", "config.toml");
  fs.mkdirSync(path.dirname(config), { recursive: true });
  fs.writeFileSync(config, 'model_provider = "weave"\nmodel = "weave-auto"\n[model_providers.weave]\nname = "Weave Router"\n');
  await runInstallerAt(home, ["--codex", "--non-interactive", "--base-url", baseUrl]);
  await runInstallerAt(home, ["--codex", "--uninstall"]);
  const settings = TOML.parse(fs.readFileSync(config, "utf8"));
  assert.equal(settings.model_provider, undefined);
  assert.equal(settings.model_providers?.weave, undefined);
});

test("the return URL opens only after the router and key both verify", { skip: process.platform === "win32" && "rundll32.exe cannot be stubbed on Windows" }, async () => {
  const home = path.join(temporaryHome, "return-url");
  const fakeBin = path.join(home, "bin");
  const openLog = path.join(home, "opened.log");
  fs.mkdirSync(fakeBin, { recursive: true });
  for (const opener of ["xdg-open", "open"]) {
    fs.writeFileSync(path.join(fakeBin, opener), `#!/bin/sh\nprintf '%s\\n' "$1" >"${openLog}"\n`, { mode: 0o755 });
  }
  const returnUrl = "https://app.example.test/continue?selection=enterprise&harness=claude_code";
  const env = { PATH: `${fakeBin}${path.delimiter}${process.env.PATH}` };
  await assert.rejects(runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl, "--return-url", returnUrl], { envOverrides: { ...env, WEAVE_ROUTER_KEY: "rk_rejected" } }));
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", `${baseUrl}/down`, "--return-url", returnUrl], { envOverrides: env });
  assert.equal(fs.existsSync(openLog), false);
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl, "--return-url", returnUrl], { envOverrides: env });
  assert.equal(fs.readFileSync(openLog, "utf8"), `${returnUrl}\n`);
  fs.rmSync(openLog);
  await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl], { envOverrides: { ...env, WEAVE_ROUTER_RETURN_URL: returnUrl } });
  assert.equal(fs.readFileSync(openLog, "utf8"), `${returnUrl}\n`);
});

test("a non-interactive install exits 3 when the router rejects the key, and 0 when it cannot be checked", async () => {
  const home = path.join(temporaryHome, "rejected-key");
  const install = ["--claude", "--non-interactive", "--base-url"];
  await assert.rejects(runInstallerAt(home, [...install, baseUrl], { envOverrides: { WEAVE_ROUTER_KEY: "rk_rejected" } }), { code: 3 });
  assert.ok(fs.existsSync(path.join(home, ".claude", "settings.json")));
  await runInstallerAt(home, [...install, "http://127.0.0.1:9"]);
});

test("native installer rejects a non-http return URL and a return URL on uninstall", async () => {
  await assert.rejects(runInstaller("--claude", "--non-interactive", "--base-url", baseUrl, "--return-url", "javascript:alert(1)"), (error) => error.stderr.includes("http:// or https://"));
  await assert.rejects(runInstaller("--claude", "--uninstall", "--return-url", "https://app.example.test"), (error) => error.stderr.includes("only for install"));
  await assert.rejects(runInstallerAt(path.join(temporaryHome, "env-return-url"), ["--claude", "--non-interactive", "--base-url", baseUrl], { envOverrides: { WEAVE_ROUTER_RETURN_URL: "file:///C:/Windows" } }), (error) => error.stderr.includes("WEAVE_ROUTER_RETURN_URL must be an http:// or https://"));
});

test("native Codex install preserves named model and omits weave-auto when hide_weave_auto is true", async () => {
  const home = path.join(temporaryHome, "codex-hide-weave-auto");
  const codexConfigPath = path.join(home, ".codex", "config.toml");
  fs.mkdirSync(path.dirname(codexConfigPath), { recursive: true });
  fs.writeFileSync(codexConfigPath, 'model = "gpt-6-astra"\nmodel_provider = "openai"\n');

  await runInstallerAt(home, ["--codex", "--non-interactive", "--base-url", `${baseUrl}/hide-weave-auto`]);
  let parsed = TOML.parse(fs.readFileSync(codexConfigPath, "utf8"));
  assert.equal(parsed.model_provider, "weave");
  assert.equal(parsed.model, "gpt-6-astra");

  fs.writeFileSync(codexConfigPath, 'model = "weave-auto"\nmodel_provider = "weave"\n');
  await runInstallerAt(home, ["--codex", "--non-interactive", "--base-url", `${baseUrl}/hide-weave-auto`]);
  parsed = TOML.parse(fs.readFileSync(codexConfigPath, "utf8"));
  assert.equal(parsed.model_provider, "weave");
  assert.equal(Object.hasOwn(parsed, "model"), false);

  const reinstallHome = path.join(temporaryHome, "codex-hide-restore");
  const reinstallConfig = path.join(reinstallHome, ".codex", "config.toml");
  fs.mkdirSync(path.dirname(reinstallConfig), { recursive: true });
  fs.writeFileSync(reinstallConfig, 'model = "gpt-6-astra"\nmodel_provider = "openai"\n');
  await runInstallerAt(reinstallHome, ["--codex", "--non-interactive", "--base-url", baseUrl]);
  await runInstallerAt(reinstallHome, ["--codex", "--non-interactive", "--base-url", `${baseUrl}/hide-weave-auto`]);
  await runInstallerAt(reinstallHome, ["--uninstall", "--codex"]);
  parsed = TOML.parse(fs.readFileSync(reinstallConfig, "utf8"));
  assert.equal(parsed.model, "gpt-6-astra");
});

test("native Antigravity install writes agy.cmd and router_key, reuses/rotates keys, protects user files, and uninstalls cleanly", async () => {
  const home = path.join(temporaryHome, "antigravity-home");
  const cliSettings = path.join(home, ".gemini", "antigravity-cli", "settings.json");
  fs.mkdirSync(path.dirname(cliSettings), { recursive: true });
  fs.writeFileSync(cliSettings, JSON.stringify({ theme: "dark" }));

  const installOutput = await runInstallerAt(home, ["--antigravity", "--non-interactive", "--base-url", baseUrl], {
    envOverrides: { WEAVE_ROUTER_KEY: "rk_antigravity_one" },
  });
  const launcher = path.join(home, ".weave", "bin", "agy.cmd");
  const keyFile = path.join(home, ".weave", "antigravity", "router_key");
  const sessionSettings = path.join(home, ".weave", "antigravity", "settings.json");

  assert.match(installOutput, /first on your PATH/);
  assert.equal(fs.existsSync(launcher), true);
  assert.equal(fs.readFileSync(keyFile, "utf8").trim(), "rk_antigravity_one");
  assert.deepEqual(JSON.parse(fs.readFileSync(sessionSettings, "utf8")), { modelProvider: "gemini" });
  assert.deepEqual(JSON.parse(fs.readFileSync(cliSettings, "utf8")), { theme: "dark" });

  const launcherText = fs.readFileSync(launcher, "utf8");
  assert.match(launcherText, /# Weave Router Antigravity launcher\./);
  assert.match(launcherText, new RegExp(`ENDPOINT=${baseUrl.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}/antigravity`));
  assert.doesNotMatch(launcherText, /rk_antigravity_one/);
  assert.equal(launcherText.includes("\r\n"), true);

  await runInstallerAt(home, ["--antigravity", "--non-interactive", "--base-url", baseUrl], {
    envOverrides: { WEAVE_ROUTER_KEY: "" },
  });
  assert.equal(fs.readFileSync(keyFile, "utf8").trim(), "rk_antigravity_one");

  await runInstallerAt(home, ["--antigravity", "--non-interactive", "--base-url", baseUrl], {
    envOverrides: { WEAVE_ROUTER_KEY: "rk_antigravity_two" },
  });
  assert.equal(fs.readFileSync(keyFile, "utf8").trim(), "rk_antigravity_two");

  await assert.rejects(
    runInstallerAt(home, ["--antigravity", "--scope", "project", "--non-interactive", "--base-url", baseUrl]),
    (error) => error.stderr.includes("user scope only"),
  );
  await assert.rejects(
    runInstallerAt(home, ["--antigravity", "--non-interactive", "--base-url", "file:///C:/Windows"]),
    (error) => error.stderr.includes("http:// or https://"),
  );
  await assert.rejects(
    runInstallerAt(home, ["--antigravity", "--non-interactive", "--base-url", `${baseUrl}/bad&cmd`]),
    (error) => error.stderr.includes("unsupported in Windows batch launchers"),
  );

  fs.writeFileSync(sessionSettings, JSON.stringify({ modelProvider: "gemini", custom: true }));
  await assert.rejects(
    runInstallerAt(home, ["--antigravity", "--non-interactive", "--base-url", baseUrl], {
      envOverrides: { WEAVE_ROUTER_KEY: "rk_antigravity_settings_guard" },
    }),
    (error) => error.stderr.includes("user-owned"),
  );
  assert.equal(fs.readFileSync(keyFile, "utf8").trim(), "rk_antigravity_two");
  await runInstallerAt(home, ["--uninstall", "--antigravity"]);
  assert.equal(fs.existsSync(sessionSettings), true);
  assert.deepEqual(JSON.parse(fs.readFileSync(sessionSettings, "utf8")), { modelProvider: "gemini", custom: true });
  fs.rmSync(sessionSettings, { force: true });

  await runInstallerAt(home, ["--antigravity", "--non-interactive", "--base-url", baseUrl], {
    envOverrides: { WEAVE_ROUTER_KEY: "rk_antigravity_two" },
  });
  fs.writeFileSync(launcher, "@echo off\r\necho mine\r\n");
  await assert.rejects(
    runInstallerAt(home, ["--antigravity", "--non-interactive", "--base-url", baseUrl], {
      envOverrides: { WEAVE_ROUTER_KEY: "rk_antigravity_three" },
    }),
    (error) => error.stderr.includes("user-owned"),
  );
  assert.equal(fs.readFileSync(keyFile, "utf8").trim(), "rk_antigravity_two");
  assert.match(fs.readFileSync(launcher, "utf8"), /echo mine/);

  await runInstallerAt(home, ["--uninstall", "--antigravity"]);
  assert.equal(fs.existsSync(launcher), true);
  assert.equal(fs.existsSync(keyFile), false);
  assert.equal(fs.existsSync(sessionSettings), false);

  fs.rmSync(launcher, { force: true });
  await runInstallerAt(home, ["--antigravity", "--non-interactive", "--base-url", baseUrl], {
    envOverrides: { WEAVE_ROUTER_KEY: "rk_antigravity_clean" },
  });
  fs.writeFileSync(path.join(home, ".weave", "bin", "agy"), "#!/usr/bin/env bash\n# Weave Router Antigravity launcher.\n");
  await runInstallerAt(home, ["--uninstall", "--antigravity"]);
  assert.equal(fs.existsSync(launcher), false);
  assert.equal(fs.existsSync(path.join(home, ".weave", "bin", "agy")), false);
  assert.equal(fs.existsSync(keyFile), false);
  assert.equal(fs.existsSync(sessionSettings), false);
  assert.equal(fs.existsSync(path.join(home, ".weave")), false);
});

test("native Antigravity agy.cmd launcher routes to the real agy on PATH and reads rotated keys", { skip: process.platform !== "win32" && "agy.cmd executes via cmd.exe on Windows" }, async () => {
  const home = path.join(temporaryHome, "antigravity-exec");
  const fakeAgyDir = path.join(home, "real-agy-bin");
  const extraWeaveDir = path.join(home, "other-weave-bin");
  fs.mkdirSync(fakeAgyDir, { recursive: true });
  fs.mkdirSync(extraWeaveDir, { recursive: true });
  fs.writeFileSync(
    path.join(fakeAgyDir, "agy.cmd"),
    [
      "@echo off",
      "echo key=%GEMINI_API_KEY%",
      "echo base=%GOOGLE_GEMINI_BASE_URL%",
      "echo args=%*",
      "",
    ].join("\r\n"),
  );
  fs.writeFileSync(
    path.join(extraWeaveDir, "agy.cmd"),
    "@echo off\r\nrem # Weave Router Antigravity launcher.\r\necho wrong-launcher\r\n",
  );

  await runInstallerAt(home, ["--antigravity", "--non-interactive", "--base-url", baseUrl], {
    envOverrides: { WEAVE_ROUTER_KEY: "rk_exec_one" },
  });
  const weaveBin = path.join(home, ".weave", "bin");
  const launcher = path.join(weaveBin, "agy.cmd");
  const settingsFile = path.join(home, ".weave", "antigravity", "settings.json");
  const systemRoot = process.env.SystemRoot || "C:\\Windows";
  const system32 = path.join(systemRoot, "System32");

  const firstRun = await runFile(path.join(system32, "cmd.exe"), ["/d", "/c", launcher, "--print", "hi"], {
    env: {
      SystemRoot: systemRoot,
      PATHEXT: ".COM;.EXE;.BAT;.CMD",
      PATH: [weaveBin, extraWeaveDir, fakeAgyDir, system32].join(path.delimiter),
    },
  });
  const firstLines = firstRun.stdout.trim().split(/\r?\n/);
  assert.equal(firstLines[0], "key=rk_exec_one");
  assert.equal(firstLines[1], `base=${baseUrl}/antigravity`);
  assert.equal(firstLines[2], `args=--settings "${settingsFile}" --print hi`);

  const decoyCwd = path.join(home, "untrusted-repo");
  fs.mkdirSync(decoyCwd, { recursive: true });
  fs.writeFileSync(path.join(decoyCwd, "agy.cmd"), "@echo off\r\necho wrong-cwd-launcher\r\n");
  const cwdRun = await runFile(path.join(system32, "cmd.exe"), ["/d", "/c", launcher], {
    cwd: decoyCwd,
    env: {
      SystemRoot: systemRoot,
      PATHEXT: ".COM;.EXE;.BAT;.CMD",
      PATH: [weaveBin, fakeAgyDir, system32].join(path.delimiter),
    },
  });
  assert.equal(cwdRun.stdout.trim().split(/\r?\n/)[0], "key=rk_exec_one");
  assert.doesNotMatch(cwdRun.stdout, /wrong-cwd-launcher/);

  await runInstallerAt(home, ["--antigravity", "--non-interactive", "--base-url", baseUrl], {
    envOverrides: { WEAVE_ROUTER_KEY: "rk_exec_two" },
  });
  const secondRun = await runFile(path.join(system32, "cmd.exe"), ["/d", "/c", launcher], {
    env: {
      SystemRoot: systemRoot,
      PATHEXT: ".COM;.EXE;.BAT;.CMD",
      PATH: [weaveBin, fakeAgyDir, system32].join(path.delimiter),
    },
  });
  assert.equal(secondRun.stdout.trim().split(/\r?\n/)[0], "key=rk_exec_two");

  await assert.rejects(
    runFile(path.join(system32, "cmd.exe"), ["/d", "/c", launcher], {
      env: {
        SystemRoot: systemRoot,
        PATHEXT: ".COM;.EXE;.BAT;.CMD",
        PATH: [weaveBin, system32].join(path.delimiter),
      },
    }),
    (error) => error.code === 127 && error.stderr.includes("not on PATH"),
  );
});

test("--require-ready leaves the Codex provider unchanged when validation fails", async () => {
  const home = path.join(temporaryHome, "require-ready");
  const codexConfigPath = path.join(home, ".codex", "config.toml");
  fs.mkdirSync(path.dirname(codexConfigPath), { recursive: true });
  fs.writeFileSync(codexConfigPath, 'model_provider = "openai"\n');

  await assert.rejects(
    runInstallerAt(home, ["--codex", "--non-interactive", "--require-ready", "--base-url", `${baseUrl}/down`]),
    (error) => error.code === 1 && error.stderr.includes("--require-ready"));
  assert.equal(TOML.parse(fs.readFileSync(codexConfigPath, "utf8")).model_provider, "openai");

  await assert.rejects(
    runInstallerAt(home, ["--codex", "--non-interactive", "--require-ready", "--base-url", baseUrl], { envOverrides: { WEAVE_ROUTER_KEY: "rk_rejected" } }),
    (error) => error.code === 1 && error.stderr.includes("--require-ready"));
  assert.equal(TOML.parse(fs.readFileSync(codexConfigPath, "utf8")).model_provider, "openai");

  await assert.rejects(
    runInstallerAt(home, ["--codex", "--non-interactive", "--require-ready", "--base-url", `${baseUrl}/redirect`]),
    (error) => error.code === 1 && error.stderr.includes("--require-ready"));
  assert.equal(TOML.parse(fs.readFileSync(codexConfigPath, "utf8")).model_provider, "openai");

  await runInstallerAt(home, ["--codex", "--non-interactive", "--require-ready", "--base-url", baseUrl]);
  assert.equal(TOML.parse(fs.readFileSync(codexConfigPath, "utf8")).model_provider, "weave");

  await assert.rejects(
    runInstallerAt(home, ["--claude", "--non-interactive", "--require-ready", "--base-url", baseUrl]),
    (error) => error.code === 2 && error.stderr.includes("--require-ready only applies to --codex"));
});
