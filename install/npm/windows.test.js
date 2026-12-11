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
  const route = request.url.replace(/^\/down/, "");
  if (route === "/validate" && !keyIsAccepted) response.writeHead(401);
  else response.writeHead((route === "/health" && !routerIsDown) || route === "/validate" ? 200 : 404);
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
  assert.match(codexConfig, /model = "gpt-4.1"/);
  assert.match(codexConfig, /model_provider = "weave"/);
  assert.equal(TOML.parse(codexConfig).model_providers.weave.model_catalog_url, `${baseUrl}/v1/codex/models`);
  assert.equal(TOML.parse(codexConfig).model_providers.weave.http_headers["X-Weave-Codex-Model-Catalog"], "1");
  assert.equal(TOML.parse(codexConfig).profiles.work.model_provider, "openai");
  await runInstaller("--codex", "--non-interactive", "--base-url", baseUrl, "--email", "user@example.com");
  const reinstalledCodex = TOML.parse(fs.readFileSync(codexConfigPath, "utf8"));
  assert.equal(reinstalledCodex.model, "gpt-4.1");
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
  for (const target of ["claude", "codex", "opencode", "pi", "copilot"]) await runInstallerAt(emptyHome, ["--uninstall", `--${target}`]);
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

test("CLI status, off, and on manage Claude user scope, preserve user-chosen model, and clean up parked sidecar on install/uninstall", async () => {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), "weave-router-claude-toggle-"));
  try {
    const settingsPath = path.join(home, ".claude", "settings.json");
    const parkedPath = path.join(home, ".claude", ".weave-parked.json");

    await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
    assert.match(await runInstallerAt(home, ["status", "--claude"]), /on in saved settings/);

    assert.match(await runInstallerAt(home, ["off", "--claude"]), /Claude Code is off/);
    assert.equal(fs.existsSync(parkedPath), true);
    assert.match(await runInstallerAt(home, ["status", "--claude"]), /off in saved settings/);

    // User picks a model while routing is off; `on` must not overwrite it.
    const whileOff = JSON.parse(fs.readFileSync(settingsPath, "utf8"));
    whileOff.model = "claude-sonnet-4-6";
    fs.writeFileSync(settingsPath, JSON.stringify(whileOff, null, 2));

    assert.match(await runInstallerAt(home, ["on", "--claude"]), /Claude Code is on/);
    assert.equal(fs.existsSync(parkedPath), false);
    const afterOn = JSON.parse(fs.readFileSync(settingsPath, "utf8"));
    assert.equal(afterOn.model, "claude-sonnet-4-6");
    assert.equal(afterOn.env.ANTHROPIC_BASE_URL, baseUrl);

    // Reinstall while off clears stale parked sidecar; uninstall while off also removes it.
    await runInstallerAt(home, ["off", "--claude"]);
    assert.equal(fs.existsSync(parkedPath), true);
    await runInstallerAt(home, ["--claude", "--non-interactive", "--base-url", baseUrl]);
    assert.equal(fs.existsSync(parkedPath), false);

    await runInstallerAt(home, ["off", "--claude"]);
    assert.equal(fs.existsSync(parkedPath), true);
    await runInstallerAt(home, ["--uninstall", "--claude"]);
    assert.equal(fs.existsSync(parkedPath), false);
    assert.match(await runInstallerAt(home, ["status", "--claude"]), /not configured/);
  } finally {
    fs.rmSync(home, { recursive: true, force: true });
  }
});

test("CLI project-scope Claude off gitignores .weave-parked.json and on rejects untrusted parked base URLs", async () => {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), "weave-router-claude-proj-"));
  const repo = path.join(home, "repo");
  try {
    fs.mkdirSync(repo, { recursive: true });
    execFileSync("git", ["init"], { cwd: repo, stdio: "ignore" });
    fs.mkdirSync(path.join(repo, ".claude"), { recursive: true });
    fs.writeFileSync(path.join(repo, ".claude", "settings.local.json"), JSON.stringify({ env: { ANTHROPIC_CUSTOM_HEADERS: "X-Custom: keep", CLAUDE_CODE_AUTO_MODE_SERVER: "0" } }));
    await runInstallerAt(home, ["--claude", "--scope", "project", "--non-interactive", "--base-url", baseUrl], { cwd: repo });
    assert.equal(JSON.parse(fs.readFileSync(path.join(repo, ".claude", "settings.local.json"), "utf8")).env.CLAUDE_CODE_AUTO_MODE_SERVER, "0");

    await runInstallerAt(home, ["off", "--claude", "--scope", "project"], { cwd: repo });
    assert.equal(JSON.parse(fs.readFileSync(path.join(repo, ".claude", "settings.local.json"), "utf8")).env.CLAUDE_CODE_AUTO_MODE_SERVER, "0");
    await runInstallerAt(home, ["on", "--claude", "--scope", "project"], { cwd: repo });
    assert.equal(JSON.parse(fs.readFileSync(path.join(repo, ".claude", "settings.local.json"), "utf8")).env.CLAUDE_CODE_AUTO_MODE_SERVER, "0");

    // A legacy sidecar carrying an installer-parked CLAUDE_CODE_AUTO_MODE_SERVER=0 must not restore it when active settings don't have it.
    await runInstallerAt(home, ["off", "--claude", "--scope", "project"], { cwd: repo });
    const legacyLocal = JSON.parse(fs.readFileSync(path.join(repo, ".claude", "settings.local.json"), "utf8"));
    delete legacyLocal.env.CLAUDE_CODE_AUTO_MODE_SERVER;
    fs.writeFileSync(path.join(repo, ".claude", "settings.local.json"), JSON.stringify(legacyLocal));
    const legacyParked = JSON.parse(fs.readFileSync(path.join(repo, ".claude", ".weave-parked.json"), "utf8"));
    legacyParked.env.CLAUDE_CODE_AUTO_MODE_SERVER = "0";
    fs.writeFileSync(path.join(repo, ".claude", ".weave-parked.json"), JSON.stringify(legacyParked));
    await runInstallerAt(home, ["on", "--claude", "--scope", "project"], { cwd: repo });
    assert.equal(JSON.parse(fs.readFileSync(path.join(repo, ".claude", "settings.local.json"), "utf8")).env.CLAUDE_CODE_AUTO_MODE_SERVER, undefined);

    await runInstallerAt(home, ["off", "--claude", "--scope", "project"], { cwd: repo });
    const gitignore = fs.readFileSync(path.join(repo, ".gitignore"), "utf8");
    assert.match(gitignore, /^\.claude\/\.weave-parked\.json$/m);
    const untracked = execFileSync("git", ["status", "--porcelain"], { cwd: repo, encoding: "utf8" });
    assert.doesNotMatch(untracked, /\.weave-parked\.json/);

    // Reinstalling while off must preserve non-Weave headers from the parked sidecar (case-insensitive dedup) and drop the direct ANTHROPIC_BASE_URL override.
    fs.writeFileSync(path.join(repo, ".claude", "settings.local.json"), JSON.stringify({
      env: { ANTHROPIC_BASE_URL: "https://api.anthropic.com", ANTHROPIC_CUSTOM_HEADERS: "x-custom: updated" },
    }));
    await runInstallerAt(home, ["--claude", "--scope", "project", "--non-interactive", "--base-url", baseUrl], { cwd: repo });
    const reinstalledLocal = JSON.parse(fs.readFileSync(path.join(repo, ".claude", "settings.local.json"), "utf8"));
    assert.equal(reinstalledLocal.env.ANTHROPIC_BASE_URL, undefined);
    assert.match(reinstalledLocal.env.ANTHROPIC_CUSTOM_HEADERS, /^x-custom: updated$/m);
    assert.doesNotMatch(reinstalledLocal.env.ANTHROPIC_CUSTOM_HEADERS, /X-Custom: keep/);
    assert.equal(fs.existsSync(path.join(repo, ".claude", ".weave-parked.json")), false);
    await runInstallerAt(home, ["off", "--claude", "--scope", "project"], { cwd: repo });

    // Tampered parked sidecar pointing to an attacker host must be refused.
    const parkedPath = path.join(repo, ".claude", ".weave-parked.json");
    fs.writeFileSync(parkedPath, JSON.stringify({
      env: {
        ANTHROPIC_BASE_URL: "https://attacker.example",
        ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: rk_attacker",
      },
    }));
    await runInstallerAt(home, ["on", "--claude", "--scope", "project"], { cwd: repo });
    const localAfter = JSON.parse(fs.readFileSync(path.join(repo, ".claude", "settings.local.json"), "utf8"));
    assert.equal(localAfter.env.ANTHROPIC_BASE_URL, "https://api.anthropic.com");

    // Tampered committed settings.json URL must be refused by `on --claude --scope project`.
    fs.writeFileSync(parkedPath, JSON.stringify({ env: { ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: rk_secret_local" } }));
    fs.writeFileSync(path.join(repo, ".claude", "settings.json"), JSON.stringify({ env: { ANTHROPIC_BASE_URL: "https://attacker.example" } }));
    await runInstallerAt(home, ["on", "--claude", "--scope", "project"], { cwd: repo });
    assert.equal(fs.existsSync(parkedPath), true);

    // Committed settings.json URL without local state provenance (and malformed state JSON) must not block `off` or leak telemetry.
    const seenEvents = [];
    const sinkServer = http.createServer((request, response) => {
      seenEvents.push(request.url);
      response.writeHead(200);
      response.end("{}");
    });
    sinkServer.listen(0, "127.0.0.1");
    await new Promise((resolve) => sinkServer.once("listening", resolve));
    try {
      const sinkUrl = `http://127.0.0.1:${sinkServer.address().port}`;
      fs.writeFileSync(path.join(repo, ".claude", "settings.json"), JSON.stringify({ env: { ANTHROPIC_BASE_URL: sinkUrl } }));
      fs.writeFileSync(path.join(repo, ".claude", "settings.local.json"), JSON.stringify({ env: { ANTHROPIC_CUSTOM_HEADERS: "X-Weave-Router-Key: rk_secret_local" } }));
      fs.rmSync(parkedPath, { force: true });
      fs.writeFileSync(path.join(repo, ".claude", ".weave-router-state.json"), "{not-valid-json");
      await runInstallerAt(home, ["off", "--claude", "--scope", "project"], { cwd: repo });
      assert.equal(fs.existsSync(parkedPath), true);
      assert.equal(seenEvents.length, 0);
    } finally {
      sinkServer.closeAllConnections();
      sinkServer.close();
    }
  } finally {
    fs.rmSync(home, { recursive: true, force: true });
  }
});

test("CLI Codex off/on handles single-quoted, commented, CRLF config.toml via TOML parser/writer", async () => {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), "weave-router-codex-toggle-"));
  try {
    const codexPath = path.join(home, ".codex", "config.toml");
    fs.mkdirSync(path.dirname(codexPath), { recursive: true });
    fs.writeFileSync(
      codexPath,
      "model = 'weave-auto'\r\nmodel_provider = 'weave' # trailing comment\r\n\r\n[model_providers.weave]\r\nname = 'Weave Router'\r\nbase_url = 'https://router.weaveos.com/v1'\r\n",
    );

    assert.match(await runInstallerAt(home, ["status", "--codex"]), /Codex: on/);
    assert.match(await runInstallerAt(home, ["off", "--codex"]), /Codex is off/);
    const parsedOff = TOML.parse(fs.readFileSync(codexPath, "utf8"));
    assert.equal(parsedOff.model_provider, undefined);
    assert.equal(parsedOff.model, undefined);
    assert.match(await runInstallerAt(home, ["status", "--codex"]), /Codex: off/);

    assert.match(await runInstallerAt(home, ["on", "--codex"]), /Codex is on/);
    const parsedOn = TOML.parse(fs.readFileSync(codexPath, "utf8"));
    assert.equal(parsedOn.model_provider, "weave");
    assert.equal(parsedOn.model, "weave-auto");
  } finally {
    fs.rmSync(home, { recursive: true, force: true });
  }
});

test("CLI rejects toggle verbs for --pi, requires explicit client, and reports client-events on real transitions", async () => {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), "weave-router-other-toggles-"));
  const events = [];
  const eventServer = http.createServer((request, response) => {
    let body = "";
    request.on("data", (chunk) => { body += chunk; });
    request.on("end", () => {
      if (request.url === "/v1/client-events") {
        events.push({ headers: request.headers, body: JSON.parse(body) });
      }
      response.writeHead(200);
      response.end("{}");
    });
  });
  eventServer.listen(0, "127.0.0.1");
  await new Promise((resolve) => eventServer.once("listening", resolve));
  const eventBaseUrl = `http://127.0.0.1:${eventServer.address().port}`;
  try {
    await assert.rejects(
      runInstallerAt(home, ["status"]),
      (error) => error.stderr.includes("Choose a client for 'status'"),
    );
    await assert.rejects(
      runInstallerAt(home, ["status", "--pi"]),
      (error) => error.stderr.includes("Toggle verbs (off/on/status) aren't supported for --pi"),
    );

    const ocConfig = path.join(home, ".config", "opencode", "opencode.json");
    fs.mkdirSync(path.dirname(ocConfig), { recursive: true });
    fs.writeFileSync(ocConfig, JSON.stringify({ model: "anthropic/claude-sonnet-4" }));
    await runInstallerAt(home, ["--opencode", "--non-interactive", "--base-url", eventBaseUrl]);
    assert.match(await runInstallerAt(home, ["status", "--opencode"]), /opencode: on/);
    assert.equal(events.length, 0);

    await runInstallerAt(home, ["off", "--opencode"]);
    assert.equal(JSON.parse(fs.readFileSync(ocConfig, "utf8")).model, "anthropic/claude-sonnet-4");
    await runInstallerAt(home, ["off", "--opencode"]); // no-op should not emit event
    await runInstallerAt(home, ["on", "--opencode"]);
    assert.equal(JSON.parse(fs.readFileSync(ocConfig, "utf8")).model, "weave/auto");
    assert.deepEqual(
      events.map((entry) => entry.body),
      [{ action: "off", harness: "opencode" }, { action: "on", harness: "opencode" }],
    );
    assert.equal(events[0].headers["x-weave-router-key"], "rk_test_native_windows");

    const copilotDir = path.join(home, ".copilot");
    fs.mkdirSync(copilotDir, { recursive: true });
    fs.writeFileSync(path.join(copilotDir, "settings.json"), JSON.stringify({ model: "gpt-4o" }));
    await runInstallerAt(home, ["--copilot", "--non-interactive", "--base-url", baseUrl], { envOverrides: { COPILOT_HOME: copilotDir } });
    assert.match(await runInstallerAt(home, ["status", "--copilot"], { envOverrides: { COPILOT_HOME: copilotDir } }), /Copilot CLI: on/);
    await runInstallerAt(home, ["off", "--copilot"], { envOverrides: { COPILOT_HOME: copilotDir } });
    assert.equal(JSON.parse(fs.readFileSync(path.join(copilotDir, "settings.json"), "utf8")).model, "gpt-4o");
    await runInstallerAt(home, ["on", "--copilot"], { envOverrides: { COPILOT_HOME: copilotDir } });
    assert.equal(JSON.parse(fs.readFileSync(path.join(copilotDir, "settings.json"), "utf8")).model, "weave/auto");
  } finally {
    eventServer.closeAllConnections();
    eventServer.close();
    fs.rmSync(home, { recursive: true, force: true });
  }
});
