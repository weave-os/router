#!/usr/bin/env node
// Native Windows entrypoint. PowerShell users do not need Git Bash, jq, or
// another installation beyond the npx command they already ran.

const fs = require("node:fs");
const { execFileSync, spawn } = require("node:child_process");
const path = require("node:path");
const { emitKeypressEvents } = require("node:readline");
const readline = require("node:readline/promises");
const { stdin, stdout } = require("node:process");
const TOML = require("smol-toml");
// Same status install.sh uses for a key the router refused.
const EXIT_KEY_REJECTED = 3;
const git = require("isomorphic-git");

const defaultBaseUrl = process.env.WEAVE_ROUTER_URL || "https://router.weaveos.com";
const packageName = process.env.WEAVE_ROUTER_NPM_PACKAGE || "@weave-os/router";
const claudeAttribution = {
  commit: "Co-Authored-By: Weave Router <router@weaveos.com>",
  pr: "🤖 Generated with [Weave Router](https://router.weaveos.com)",
};
const legacyAttributionPR = "🤖 Generated with [Weave Router](https://router.workweave.ai)";

let patchToml;

async function initTomlPatch() {
  if (!patchToml) ({ patch: patchToml } = await import("@decimalturn/toml-patch"));
}

async function main() {
  await initTomlPatch();
  const options = parseArgs(process.argv.slice(2));
  if (options.help) {
    console.log("Usage: npx @weave-os/router [install|status|on|off|--uninstall] [--claude|--codex|--opencode|--pi|--copilot] [--wire anthropic|openai] [--scope user|project] [--dir PATH] [--base-url URL] [--email EMAIL] [--return-url URL] [--non-interactive] [--no-attribution]");
    console.log("On Windows, install, status, on, off, and --uninstall run natively in Node.js; no Git Bash or jq is needed.");
    return;
  }
  const toggleModes = new Set(["status", "on", "off"]);
  if (options.mode !== "install" && options.mode !== "uninstall" && !toggleModes.has(options.mode)) {
    throw new Error("This Windows release supports install, status, on, off, and --uninstall. Other router commands are not yet available natively.");
  }
  if (options.returnUrl && options.mode !== "install") throw new Error("--return-url is supported only for install.");
  // npx.cmd re-parses arguments through cmd.exe, which splits a URL at '&'; the PowerShell command passes it by env instead.
  if (!options.returnUrl && options.mode === "install" && process.env.WEAVE_ROUTER_RETURN_URL) {
    options.returnUrl = validReturnUrl(process.env.WEAVE_ROUTER_RETURN_URL, "WEAVE_ROUTER_RETURN_URL");
  }
  if (options.target === "copilot" && options.scope === "project") throw new Error("--copilot installs in user scope only (Copilot CLI has no project-level providers.json).");
  if (options.wire && options.target !== "copilot") throw new Error("--wire only applies to --copilot.");
  if (options.scope === "project" && !options.directory) {
    options.directory = findGitRoot(process.cwd());
    if (!options.directory) throw new Error("--scope project must run inside a git repo, or pass --dir <path>.");
  }

  const root = path.resolve(options.directory || process.env.USERPROFILE || process.env.HOME);
  if (toggleModes.has(options.mode) && !options.target) {
    throw new Error(`Choose a client for '${options.mode}': pass --claude, --codex, --opencode, or --copilot.`);
  }
  const target = options.target || (options.nonInteractive ? "claude" : await selectTarget());
  if (toggleModes.has(options.mode) && target === "pi") {
    throw new Error(`Toggle verbs (off/on/status) aren't supported for --pi. Use 'npx ${packageName} --uninstall --pi' to remove, or re-run the installer to refresh.`);
  }
  if (target === "copilot" && options.scope === "project") throw new Error("--copilot installs in user scope only (Copilot CLI has no project-level providers.json).");
  const paths = configPaths(root, target, options.scope, options.explicitDirectory);
  for (const filePath of Object.values(paths).filter(Boolean)) {
    if (options.scope === "project") refuseSymlink(path.dirname(filePath));
    refuseSymlink(filePath);
  }

  if (options.mode === "uninstall") {
    uninstall(paths, target);
    console.log(`Weave Router removed from ${target} settings.`);
    return;
  }
  if (toggleModes.has(options.mode)) {
    if ((options.mode === "off" || options.mode === "on") && options.scope === "project" && (target === "claude" || target === "opencode")) {
      await ensureProjectFilesPrivate(root, target);
    }
    const eventInfo = toggleTarget(options.mode, target, paths, root, options.scope);
    if (eventInfo?.changed) {
      await reportClientEvent(options.mode, target, options.baseUrl || eventInfo.endpoint, eventInfo.key);
    }
    return;
  }
  const trackedProjectPaths = options.scope === "project" ? await ensureProjectFilesPrivate(root, target) : new Set();

  const baseUrl = (options.baseUrl || defaultBaseUrl).replace(/\/+$/, "");
  let key = process.env.WEAVE_ROUTER_KEY || readInstalledKey(paths, target, trackedProjectPaths);
  if (!key && options.nonInteractive) throw new Error("--non-interactive requires WEAVE_ROUTER_KEY.");
  if (!key) {
    console.log(`Get your Weave Router API key at ${baseUrl}`);
    key = await promptForKey();
  }
  if (!key) throw new Error("No key provided.");

  const routerIsHealthy = await probe(`${baseUrl}/health`, {});
  const keyStatus = await probeStatus(`${baseUrl}/validate`, { "X-Weave-Router-Key": key });
  const keyIsValid = keyStatus >= 200 && keyStatus < 300;
  const keyIsRejected = keyStatus === 401 || keyStatus === 403;
  if (keyIsRejected) console.error("The router did not recognize this key. Copy the full key from the dashboard and re-run.");
  else if (!keyIsValid) console.warn("Warning: could not validate the key. Check the router URL and key if requests fail.");

  const email = options.email || process.env.WEAVE_USER_EMAIL || "";
  if (/[\x00-\x1f\x7f]/.test(email)) throw new Error("Email must not contain control characters.");
  if (target === "claude") installClaude(paths, baseUrl, key, email, options.attribution);
  else if (target === "codex") installCodex(paths, baseUrl, key, email);
  else if (target === "opencode") installOpenCode(paths, baseUrl, key, email);
  else if (target === "copilot") installCopilot(paths, baseUrl, key, email, options.wire);
  else installPi(paths, baseUrl, key, email);
  console.log(`Weave Router configured for ${target} at ${paths.config}.`);
  if (keyIsRejected && options.nonInteractive) {
    process.exitCode = EXIT_KEY_REJECTED;
    return;
  }
  if (!options.returnUrl) return;
  if (!routerIsHealthy || !keyIsValid) {
    console.warn("Skipping return URL because router verification did not complete successfully.");
  } else if (await openInBrowser(options.returnUrl)) {
    console.log(`Opened return URL in your browser: ${options.returnUrl}`);
  } else {
    console.warn(`Install succeeded, but no browser could be opened. Open this URL to continue: ${options.returnUrl}`);
  }
}

function validReturnUrl(value, source) {
  if (!/^https?:$/.test(safeUrlProtocol(value))) throw new Error(`${source} must be an http:// or https:// URL.`);
  return value;
}

// URL.parse needs Node 22; the package supports Node 18.
function safeUrlProtocol(value) {
  try {
    return new URL(value).protocol;
  } catch {
    return "";
  }
}

function probe(url, headers) {
  return probeStatus(url, headers).then((status) => status >= 200 && status < 300);
}

// Resolves to the HTTP status, or 0 when the router could not be reached.
function probeStatus(url, headers) {
  return fetch(url, { headers, signal: AbortSignal.timeout(5000) }).then((response) => response.status).catch(() => 0);
}

// explorer.exe can exit without opening anything, and `cmd /c start` would parse the URL's '&' query separators as shell syntax.
function openInBrowser(url) {
  const [opener, ...openerArgs] = process.platform === "win32" ? ["rundll32.exe", "url.dll,FileProtocolHandler"] : [process.platform === "darwin" ? "open" : "xdg-open"];
  return new Promise((resolve) => {
    const child = spawn(opener, [...openerArgs, url], { stdio: "ignore", windowsHide: true });
    child.once("error", () => resolve(false));
    child.once("exit", (code) => resolve(code === 0));
  });
}

function parseArgs(args) {
  const options = { mode: "install", scope: "user", target: null, nonInteractive: false, explicitDirectory: false, help: false, attribution: true };
  for (let index = 0; index < args.length; index++) {
    const arg = args[index];
    if (["--claude", "--codex", "--opencode", "--pi", "--copilot"].includes(arg)) options.target = arg.slice(2);
    else if (arg === "--uninstall") options.mode = "uninstall";
    else if (arg === "--non-interactive") options.nonInteractive = true;
    else if (arg === "--no-attribution") options.attribution = false;
    else if (arg === "--local") options.baseUrl = "http://localhost:8080";
    else if (arg === "-h" || arg === "--help") options.help = true;
    else if (arg === "--wire") {
      const value = args[++index];
      if (value !== "anthropic" && value !== "openai") throw new Error("--wire must be 'anthropic' or 'openai'.");
      options.wire = value;
    }
    else if (["--scope", "--dir", "--base-url", "--email", "--return-url"].includes(arg)) {
      const value = args[++index];
      if (!value) throw new Error(`${arg} requires a value.`);
      if (arg === "--scope") {
        if (!["user", "project"].includes(value)) throw new Error("--scope must be user or project.");
        options.scope = value;
      } else if (arg === "--dir") { options.directory = value; options.explicitDirectory = true; }
      else if (arg === "--base-url") options.baseUrl = value;
      else if (arg === "--return-url") options.returnUrl = validReturnUrl(value, arg);
      else options.email = value;
    } else if (arg === "install" || arg === "setup") {
      if (arg === "setup") throw new Error("'setup' is not yet available in the native Windows installer; choose one client with --claude or --codex.");
    } else if (["off", "--off", "on", "--on", "status", "--status"].includes(arg)) {
      options.mode = arg.replace(/^--/, "");
    } else if (["update", "--update", "models", "accounts", "login", "disable-routing"].includes(arg)) {
      options.mode = "unsupported";
    } else throw new Error(`Unsupported Windows installer option: ${arg}`);
  }
  return options;
}

function configPaths(root, target, scope, directory) {
  if (target === "claude") return {
    config: path.join(root, ".claude", "settings.json"),
    localConfig: scope === "project" ? path.join(root, ".claude", "settings.local.json") : null,
    state: path.join(root, ".claude", ".weave-router-state.json"),
    parked: path.join(root, ".claude", ".weave-parked.json"),
  };
  if (target === "codex") return { config: path.join(root, ".codex", "config.toml"), state: path.join(root, ".codex", ".weave-router-state.json") };
  if (target === "opencode") {
    const configDirectory = scope === "project" || directory
      ? root
      : path.join(process.env.XDG_CONFIG_HOME || path.join(root, ".config"), "opencode");
    return { config: path.join(configDirectory, "opencode.json"), parked: path.join(configDirectory, ".weave-parked.json") };
  }
  if (target === "copilot") {
    const copilotRoot = directory ? path.join(root, ".copilot") : process.env.COPILOT_HOME || path.join(root, ".copilot");
    return { config: path.join(copilotRoot, "providers.json"), settings: path.join(copilotRoot, "settings.json"), parked: path.join(copilotRoot, ".weave-parked.json") };
  }
  const piRoot = path.join(root, ".pi", scope === "project" || directory ? "" : "agent");
  return { config: path.join(piRoot, "models.json"), settings: path.join(piRoot, "settings.json"), state: path.join(piRoot, ".weave-router-state.json") };
}

async function ensureProjectFilesPrivate(root, target) {
  const projectConfigPaths = {
    claude: [".claude/settings.local.json", ".claude/.weave-router-state.json", ".claude/.weave-parked.json"],
    codex: [".codex/config.toml", ".codex/.weave-router-state.json"],
    opencode: ["opencode.json", ".weave-parked.json"],
    pi: [".pi/models.json", ".pi/settings.json", ".pi/.weave-router-state.json"],
  }[target];
  const gitignorePath = path.join(root, ".gitignore");
  refuseSymlink(gitignorePath);
  const repositoryRoot = findGitRoot(root);
  const trackedProjectPaths = new Set();
  if (repositoryRoot) {
    let gitDirectory = path.join(repositoryRoot, ".git");
    if (fs.statSync(gitDirectory).isFile()) {
      const gitDirectoryPointer = fs.readFileSync(gitDirectory, "utf8").trim();
      if (!gitDirectoryPointer.startsWith("gitdir: ")) throw new Error(`Invalid git directory pointer at ${gitDirectory}.`);
      gitDirectory = path.resolve(repositoryRoot, gitDirectoryPointer.slice("gitdir: ".length));
    }
    let trackedFiles;
    try {
      trackedFiles = execFileSync("git", ["-C", repositoryRoot, "ls-files", "-z", "--", ...[...projectConfigPaths, ".claude/settings.json"].map((configPath) => `:(literal)${path.relative(repositoryRoot, path.join(root, configPath)).split(path.sep).join("/")}`)], { encoding: "utf8" }).split("\0").filter(Boolean);
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
      try {
        trackedFiles = await git.listFiles({ fs, dir: repositoryRoot, gitdir: gitDirectory });
      } catch (indexError) {
        throw new Error(`Cannot safely inspect this project's Git index: ${indexError.message}. Use --scope user to install without Git.`);
      }
    }
    for (const trackedFile of trackedFiles) trackedProjectPaths.add(path.resolve(repositoryRoot, trackedFile));
  }
  const trackedFiles = projectConfigPaths.filter((configPath) => trackedProjectPaths.has(path.join(root, configPath)));
  if (trackedFiles.length) throw new Error(`Project config is already tracked by git and may expose credentials: ${trackedFiles.join(", ")}. Untrack it before installing.`);
  const existingEntries = fs.existsSync(gitignorePath) ? fs.readFileSync(gitignorePath, "utf8").split(/\r?\n/) : [];
  const missingEntries = projectConfigPaths.filter((entry) => !existingEntries.includes(entry));
  if (missingEntries.length) {
    fs.mkdirSync(root, { recursive: true });
    fs.appendFileSync(gitignorePath, `${existingEntries.length && existingEntries.at(-1) ? "\n" : ""}${missingEntries.join("\n")}\n`);
  }
  return trackedProjectPaths;
}

// Claude Code sends a picker model ID verbatim (minus [1m], which it turns into
// the 1M-context beta); the router routes only weave-auto and serves every other
// model as-is (X-Weave-Model-Passthrough).
const claudeWeaveAutoModel = "weave-auto[1m]";
const isClaudeWeaveAuto = (model) => model === "weave-auto" || model === claudeWeaveAutoModel;
const claudeWeaveAutoOption = { model: claudeWeaveAutoModel, label: "Weave Auto", description: "Weave picks the best model for each turn", behavesAs: "claude-opus-5-5" };

function stripClaudeWeaveAuto(layer) {
  if (isClaudeWeaveAuto(layer.model)) delete layer.model;
  if (!layer.modelPicker || typeof layer.modelPicker !== "object") return;
  layer.modelPicker.options = (layer.modelPicker.options || []).filter((option) => !isClaudeWeaveAuto(option?.model));
  if (!layer.modelPicker.options.length) delete layer.modelPicker.options;
  if (!Object.keys(layer.modelPicker).length) delete layer.modelPicker;
}

function installClaude(paths, baseUrl, key, email, attribution) {
  const settings = readJson(paths.config);
  // Same rule as install.sh: an install without our attribution block is an opt-out that reinstalls keep.
  const ownsAttribution = String(settings.attribution?.commit || "").startsWith("Co-Authored-By: Weave Router");
  const optedOutOfAttribution = Object.hasOwn(settings.env || {}, "ANTHROPIC_BASE_URL") && settings.attribution == null;
  const localSettings = paths.localConfig ? readJson(paths.localConfig) : null;
  const state = readJson(paths.state);
  state.env ||= {};
  const nativeInstalled = Boolean(state.env.ANTHROPIC_BASE_URL);
  // Earlier installs opted out of auto mode's server-side review; the router forwards it now.
  if (state.env.CLAUDE_CODE_AUTO_MODE_SERVER) {
    restoreField(settings.env, "CLAUDE_CODE_AUTO_MODE_SERVER", state.env.CLAUDE_CODE_AUTO_MODE_SERVER, "0");
    delete state.env.CLAUDE_CODE_AUTO_MODE_SERVER;
  }
  // A shell install wrote the opt-out beside the router key without native state; after a native install a "0" is the user's.
  if (!nativeInstalled) dropUntrackedAutoModeOptOut([settings, localSettings]);
  for (const field of ["ANTHROPIC_BASE_URL", "ENABLE_TOOL_SEARCH"]) state.env[field] ||= { exists: Object.hasOwn(settings.env || {}, field), value: settings.env?.[field] };
  state.attribution ||= Object.fromEntries(Object.keys(claudeAttribution).map((field) => [field, { exists: Object.hasOwn(settings.attribution || {}, field), value: settings.attribution?.[field] }]));
  state.originalAppHeaders ||= {
    config: (settings.env?.ANTHROPIC_CUSTOM_HEADERS || "").split("\n").filter((header) => /^X-App:/i.test(header)),
    localConfig: (localSettings?.env?.ANTHROPIC_CUSTOM_HEADERS ?? settings.env?.ANTHROPIC_CUSTOM_HEADERS ?? "").split("\n").filter((header) => /^X-App:/i.test(header)),
  };
  state.installedBaseUrl = baseUrl;
  const parkedHeaders = paths.parked && fs.existsSync(paths.parked) ? (readJson(paths.parked).env?.ANTHROPIC_CUSTOM_HEADERS || "") : "";
  const activeHeaders = localSettings?.env?.ANTHROPIC_CUSTOM_HEADERS ?? settings.env?.ANTHROPIC_CUSTOM_HEADERS ?? "";
  // Before passthrough every model was routed, so a saved model was never a pin:
  // move those installs (and new ones) to Weave Auto once, then keep the user's picks.
  const weaveAutoRollout = ![settings, localSettings].some((layer) => /^X-Weave-Model-Passthrough:/im.test(layer?.env?.ANTHROPIC_CUSTOM_HEADERS || ""));
  const dedupedHeaders = new Map();
  for (const rawLine of [...parkedHeaders.split("\n"), ...activeHeaders.split("\n")]) {
    const line = rawLine.trim();
    if (!line || /^X-(?:Weave-Router-Key|Weave-User-Email|Weave-User-Name|Weave-Model-Passthrough|App):/i.test(line)) continue;
    const colonIdx = line.indexOf(":");
    const keyName = colonIdx === -1 ? line.toLowerCase() : line.slice(0, colonIdx).trim().toLowerCase();
    dedupedHeaders.set(keyName, line);
  }
  const previousHeaders = [...dedupedHeaders.values()];
  const routerHeaders = [
    `X-Weave-Router-Key: ${key}`,
    ...(email ? [`X-Weave-User-Email: ${email}`] : []),
    "X-App: claude-code",
    "X-Weave-Model-Passthrough: 1",
  ];
  settings.env ||= {};
  settings.env.ANTHROPIC_BASE_URL = baseUrl;
  if (paths.localConfig) {
    if (settings.env.ANTHROPIC_CUSTOM_HEADERS) settings.env.ANTHROPIC_CUSTOM_HEADERS = settings.env.ANTHROPIC_CUSTOM_HEADERS.split("\n").filter((header) => !/^X-(?:Weave-Router-Key|Weave-User-Email|Weave-User-Name):/i.test(header)).join("\n");
    localSettings.env ||= {};
    delete localSettings.env.ANTHROPIC_BASE_URL;
    if (localSettings.env.CLAUDE_CODE_AUTO_MODE_SERVER === "0") delete localSettings.env.CLAUDE_CODE_AUTO_MODE_SERVER;
    localSettings.env.ANTHROPIC_CUSTOM_HEADERS = [...previousHeaders, ...routerHeaders].filter(Boolean).join("\n");
  } else {
    settings.env.ANTHROPIC_CUSTOM_HEADERS = [...previousHeaders, ...routerHeaders].filter(Boolean).join("\n");
  }
  settings.env.ENABLE_TOOL_SEARCH = "true";
  const modelSettings = localSettings || settings;
  const modelUnset = !process.env.ANTHROPIC_MODEL && [settings, localSettings, readJson(path.join(process.env.USERPROFILE || process.env.HOME, ".claude", "settings.json"))].every((layer) => !layer || (!Object.hasOwn(layer, "model") && !layer.env?.ANTHROPIC_MODEL));
  modelSettings.modelPicker = { ...(modelSettings.modelPicker || {}) };
  modelSettings.modelPicker.options = [claudeWeaveAutoOption, ...(modelSettings.modelPicker.options || []).filter((option) => !isClaudeWeaveAuto(option?.model))];
  if (weaveAutoRollout) {
    modelSettings.model = claudeWeaveAutoModel;
    if (modelSettings.env) delete modelSettings.env.ANTHROPIC_MODEL;
  } else if (modelUnset || modelSettings.model === "weave-auto") modelSettings.model = claudeWeaveAutoModel;
  if (attribution && (ownsAttribution || (settings.attribution == null && !optedOutOfAttribution))) {
    settings.attribution = { ...claudeAttribution, ...settings.attribution, commit: claudeAttribution.commit };
  } else if (!attribution && ownsAttribution) {
    delete settings.attribution.commit;
    if ([claudeAttribution.pr, legacyAttributionPR].includes(settings.attribution.pr)) delete settings.attribution.pr;
    if (!Object.keys(settings.attribution).length) delete settings.attribution;
  }
  writeJson(paths.config, settings);
  if (paths.localConfig) writeJson(paths.localConfig, localSettings);
  writeJson(paths.state, state);
  fs.rmSync(paths.parked, { force: true });
}

function installCodex(paths, baseUrl, key, email) {
  const settings = readToml(paths.config);
  const state = readJson(paths.state);
  state.modelProvider ||= { exists: Object.hasOwn(settings, "model_provider") && settings.model_provider !== "weave", value: settings.model_provider !== "weave" ? settings.model_provider : undefined };
  writeJson(paths.state, state);
  const currentModel = settings.model;
  const hasUserModel = typeof currentModel === "string" && currentModel !== "weave-auto";
  settings.model_provider = "weave";
  if (!hasUserModel) settings.model = "weave-auto";
  settings.model_providers ||= {};
  settings.model_providers.weave = {
    name: "Weave Router",
    base_url: `${baseUrl}/v1`,
    wire_api: "responses",
    requires_openai_auth: true,
    model_catalog_url: `${baseUrl}/v1/codex/models`,
    http_headers: {
      "X-Weave-Router-Key": key,
      ...(email ? { "X-Weave-User-Email": email } : {}),
      "X-App": "codex",
      "X-Weave-Codex-Native-Model-Pin": "1",
      "X-Weave-Codex-Model-Catalog": "1",
    },
  };
  writeToml(paths.config, settings);
}

function installOpenCode(paths, baseUrl, key, email) {
  const settings = readJson(paths.config);
  const parkedModel = readJson(paths.parked);
  if (!Object.hasOwn(parkedModel, "direct_model") && typeof settings.model === "string" && !settings.model.startsWith("weave/")) {
    writeJson(paths.parked, { direct_model: settings.model });
  }
  settings["$schema"] ||= "https://opencode.ai/config.json";
  settings.provider ||= {};
  settings.provider.weave = {
    npm: "@ai-sdk/openai",
    name: "Weave Router",
    options: {
      apiKey: key,
      baseURL: `${baseUrl}/v1`,
      headers: { "X-Weave-Router-Key": key, "X-App": "opencode", ...(email ? { "X-Weave-User-Email": email } : {}) },
    },
    models: { auto: { name: "Auto", reasoning: true, attachment: true, modalities: { input: ["text", "image", "pdf"], output: ["text"] }, limit: { context: 500000, output: 32000 } } },
  };
  settings.model = "weave/auto";
  writeJson(paths.config, settings);
}

// Copilot CLI lists providers.json models in /model next to its GitHub models,
// so the router is a selectable model rather than a replacement base URL.
function installCopilot(paths, baseUrl, key, email, requestedWire) {
  const providers = readJson(paths.config);
  const installedWire = (providers.providers || []).find((entry) => entry.name === "weave")?.type === "openai" ? "openai" : "anthropic";
  const wire = requestedWire || installedWire;
  const headers = { "X-Weave-Router-Key": key, "X-App": "copilot", ...(email ? { "X-Weave-User-Email": email } : {}) };
  const provider = wire === "openai"
    ? { name: "weave", type: "openai", baseUrl: `${baseUrl}/v1`, wireApi: "responses", headers }
    : { name: "weave", type: "anthropic", baseUrl, headers };
  const model = { id: "auto", provider: "weave", name: "Weave Router", modelId: wire === "openai" ? "gpt-5.4" : "claude-sonnet-4", maxPromptTokens: 400000, maxOutputTokens: 32000 };
  providers.providers = [...(providers.providers || []).filter((entry) => entry.name !== "weave"), provider];
  providers.models = [...(providers.models || []).filter((entry) => entry.provider !== "weave"), model];
  writeJson(paths.config, providers);
  try { fs.chmodSync(paths.config, 0o600); } catch {}
  const settings = readJson(paths.settings);
  const parked = readJson(paths.parked);
  const directModel = typeof settings.model === "string" && !settings.model.startsWith("weave/") ? settings.model : parked.direct_model || "";
  writeJson(paths.parked, { direct_model: directModel, router_model: "weave/auto" });
  settings.model = "weave/auto";
  writeJson(paths.settings, settings);
}

function installPi(paths, baseUrl, key, email) {
  const models = readJson(paths.config);
  models.providers ||= {};
  models.providers.weave = {
    baseUrl,
    api: "anthropic-messages",
    apiKey: key,
    authHeader: false,
    headers: { "X-Weave-Router-Key": key, "X-App": "pi", "x-weave-routing-marker": "off", "x-weave-routing-alpha": "0.8", "x-weave-routing-speed-weight": "0.05", "x-weave-routing-output-cost-ratio": "0.5", "x-weave-routing-expected-output-tokens": "3000", ...(email ? { "X-Weave-User-Email": email } : {}) },
    models: [{ id: "auto", name: "Weave Router", reasoning: true, input: ["text", "image"], contextWindow: 1000000, maxTokens: 64000 }],
  };
  const settings = readJson(paths.settings);
  const state = readJson(paths.state);
  if (!Object.hasOwn(state, "defaultProvider")) state.defaultProvider = { exists: Object.hasOwn(settings, "defaultProvider"), value: settings.defaultProvider };
  if (!Object.hasOwn(state, "defaultModel")) state.defaultModel = { exists: Object.hasOwn(settings, "defaultModel"), value: settings.defaultModel };
  settings.packages = [...new Set([...(settings.packages || []).filter((item) => !/^npm:@(?:workweave\/(?:pi-)?router|weave-os\/router)$/.test(item)), `npm:${packageName}`])];
  settings.defaultProvider = "weave";
  settings.defaultModel = "auto";
  writeJson(paths.config, models);
  writeJson(paths.settings, settings);
  writeJson(paths.state, state);
}

function uninstall(paths, target) {
  if (target === "claude") {
    if (!fs.existsSync(paths.config) && !fs.existsSync(paths.localConfig || "")) return;
    const settings = readJson(paths.config);
    const localSettings = paths.localConfig ? readJson(paths.localConfig) : null;
    const state = readJson(paths.state);
    const hadConfig = fs.existsSync(paths.config);
    const hadLocalConfig = paths.localConfig && fs.existsSync(paths.localConfig);
    if (!fs.existsSync(paths.state) && ![settings.env?.ANTHROPIC_CUSTOM_HEADERS, localSettings?.env?.ANTHROPIC_CUSTOM_HEADERS].some((headers) => /^X-Weave-Router-Key:/m.test(headers || ""))) return;
    restoreField(settings.env, "ANTHROPIC_BASE_URL", state.env?.ANTHROPIC_BASE_URL, state.installedBaseUrl || settings.env?.ANTHROPIC_BASE_URL);
    restoreField(settings.env, "ENABLE_TOOL_SEARCH", state.env?.ENABLE_TOOL_SEARCH, "true");
    if (state.env?.CLAUDE_CODE_AUTO_MODE_SERVER) restoreField(settings.env, "CLAUDE_CODE_AUTO_MODE_SERVER", state.env.CLAUDE_CODE_AUTO_MODE_SERVER, "0");
    if (!state.env?.ANTHROPIC_BASE_URL) dropUntrackedAutoModeOptOut([settings, localSettings]);
    for (const layer of [settings, localSettings]) if (layer) stripClaudeWeaveAuto(layer);
    const customHeaders = (headerBlock, originalAppHeaders) => {
      const preservedHeaders = (headerBlock || "").split("\n").filter((header) => !/^X-Weave-(?:Router-Key|User-Email|User-Name|Model-Passthrough):/i.test(header) && !/^X-App:\s*claude-code\s*$/i.test(header));
      if (!preservedHeaders.some((header) => /^X-App:/i.test(header))) preservedHeaders.push(...(originalAppHeaders || []));
      return preservedHeaders.filter(Boolean).join("\n");
    };
    if (settings.env?.ANTHROPIC_CUSTOM_HEADERS) {
      settings.env.ANTHROPIC_CUSTOM_HEADERS = customHeaders(settings.env.ANTHROPIC_CUSTOM_HEADERS, state.originalAppHeaders?.config);
      if (!settings.env.ANTHROPIC_CUSTOM_HEADERS) delete settings.env.ANTHROPIC_CUSTOM_HEADERS;
    }
    if (localSettings?.env?.ANTHROPIC_CUSTOM_HEADERS) {
      localSettings.env.ANTHROPIC_CUSTOM_HEADERS = customHeaders(localSettings.env.ANTHROPIC_CUSTOM_HEADERS, state.originalAppHeaders?.localConfig);
      if (!localSettings.env.ANTHROPIC_CUSTOM_HEADERS) delete localSettings.env.ANTHROPIC_CUSTOM_HEADERS;
      if (!Object.keys(localSettings.env).length) delete localSettings.env;
    }
    for (const field of Object.keys(claudeAttribution)) restoreField(settings.attribution, field, state.attribution?.[field], claudeAttribution[field]);
    if (settings.env && !Object.keys(settings.env).length) delete settings.env;
    if (settings.attribution && !Object.keys(settings.attribution).length) delete settings.attribution;
    if (hadConfig) writeJson(paths.config, settings);
    if (hadLocalConfig) writeJson(paths.localConfig, localSettings);
    fs.rmSync(paths.state, { force: true });
    fs.rmSync(paths.parked, { force: true });
  } else if (target === "codex") {
    if (!fs.existsSync(paths.config)) return;
    const settings = readToml(paths.config);
    if (!settings.model_providers?.weave?.http_headers?.["X-Weave-Router-Key"]) return;
    restoreField(settings, "model_provider", readJson(paths.state).modelProvider, "weave");
    if (settings.model === "weave-auto") delete settings.model;
    delete settings.model_providers?.weave;
    if (settings.model_providers && !Object.keys(settings.model_providers).length) delete settings.model_providers;
    writeToml(paths.config, settings);
    fs.rmSync(paths.state, { force: true });
  } else if (target === "copilot") {
    if (!fs.existsSync(paths.config)) return;
    const providers = readJson(paths.config);
    if (!(providers.providers || []).some((entry) => entry.name === "weave")) return;
    providers.providers = (providers.providers || []).filter((entry) => entry.name !== "weave");
    providers.models = (providers.models || []).filter((entry) => entry.provider !== "weave");
    const { providers: remainingProviders, models: remainingModels, ...otherFields } = providers;
    if (!remainingProviders.length && !remainingModels.length && !Object.keys(otherFields).length) fs.rmSync(paths.config, { force: true });
    else writeJson(paths.config, providers);
    if (fs.existsSync(paths.settings)) {
      const settings = readJson(paths.settings);
      if (typeof settings.model === "string" && settings.model.startsWith("weave/")) {
        const directModel = readJson(paths.parked).direct_model;
        if (directModel) settings.model = directModel;
        else delete settings.model;
        writeJson(paths.settings, settings);
      }
    }
    fs.rmSync(paths.parked, { force: true });
  } else if (target === "opencode") {
    if (!fs.existsSync(paths.config)) return;
    const settings = readJson(paths.config);
    if (!settings.provider?.weave) return;
    const parkedModel = readJson(paths.parked);
    delete settings.provider?.weave;
    if (settings.model === "weave/auto") {
      if (typeof parkedModel.direct_model === "string") settings.model = parkedModel.direct_model;
      else delete settings.model;
    }
    writeJson(paths.config, settings);
    fs.rmSync(paths.parked, { force: true });
  } else {
    if (!fs.existsSync(paths.config) && !fs.existsSync(paths.settings)) return;
    const models = readJson(paths.config);
    delete models.providers?.weave;
    if (fs.existsSync(paths.config)) writeJson(paths.config, models);
    if (fs.existsSync(paths.settings)) {
      const settings = readJson(paths.settings);
      const state = readJson(paths.state);
      settings.packages = (settings.packages || []).filter((item) => item !== `npm:${packageName}`);
      restoreField(settings, "defaultProvider", state.defaultProvider, "weave");
      restoreField(settings, "defaultModel", state.defaultModel, "auto");
      restoreField(settings, "defaultModel", state.defaultModel, "claude-sonnet-4-6");
      writeJson(paths.settings, settings);
    }
    fs.rmSync(paths.state, { force: true });
  }
}

function dropUntrackedAutoModeOptOut(layers) {
  for (const layer of layers) {
    if (layer?.env?.CLAUDE_CODE_AUTO_MODE_SERVER === "0" && /^X-Weave-Router-Key:/m.test(layer.env.ANTHROPIC_CUSTOM_HEADERS || "")) delete layer.env.CLAUDE_CODE_AUTO_MODE_SERVER;
  }
}

function restoreField(record, field, savedValue, installedValue) {
  if (!record || (record[field] !== installedValue && !(field === "pr" && record[field] === legacyAttributionPR))) return;
  if (savedValue?.exists) record[field] = savedValue.value;
  else delete record[field];
}

function readInstalledKey(paths, target, trackedProjectPaths) {
  try {
    if (target === "claude") {
      for (const configPath of [paths.localConfig, paths.config].filter(Boolean)) {
        if (trackedProjectPaths.has(configPath)) continue;
        const installedKey = (readJson(configPath).env?.ANTHROPIC_CUSTOM_HEADERS || "").match(/^X-Weave-Router-Key:\s*(\S+)/m)?.[1];
        if (installedKey) return installedKey;
      }
      return "";
    }
    if (target === "codex") return readToml(paths.config).model_providers?.weave?.http_headers?.["X-Weave-Router-Key"] || "";
    if (target === "opencode") return readJson(paths.config).provider?.weave?.options?.headers?.["X-Weave-Router-Key"] || "";
    if (target === "copilot") return (readJson(paths.config).providers || []).find((entry) => entry.name === "weave")?.headers?.["X-Weave-Router-Key"] || "";
    return readJson(paths.config).providers?.weave?.headers?.["X-Weave-Router-Key"] || "";
  } catch { return ""; }
}

async function selectTarget() {
  const terminal = readline.createInterface({ input: stdin, output: stdout });
  try {
    const answer = (await terminal.question("Install target: [1] Claude Code (default), [2] Codex, [3] OpenCode, [4] pi, [5] Copilot CLI: ")).trim();
    return ({ "": "claude", "1": "claude", "2": "codex", "3": "opencode", "4": "pi", "5": "copilot" })[answer] || (() => { throw new Error("Choose 1, 2, 3, 4, or 5."); })();
  } finally { terminal.close(); }
}

async function promptForKey() {
  stdout.write("Paste your key (rk_…): ");
  if (!stdin.isTTY || typeof stdin.setRawMode !== "function") {
    const terminal = readline.createInterface({ input: stdin, output: stdout });
    try { return (await terminal.question("")).trim(); }
    finally { terminal.close(); }
  }
  emitKeypressEvents(stdin);
  stdin.setRawMode(true);
  stdin.resume();
  return new Promise((resolve, reject) => {
    let key = "";
    const cleanup = () => {
      stdin.removeListener("keypress", onKeypress);
      stdin.setRawMode(false);
      stdout.write("\n");
    };
    const onKeypress = (character, event) => {
      if (event.ctrl && event.name === "c") {
        cleanup();
        reject(new Error("Cancelled."));
      } else if (event.name === "return" || event.name === "enter") {
        cleanup();
        resolve(key.trim());
      } else if (event.name === "backspace") {
        key = key.slice(0, -1);
      } else if (!event.ctrl && !event.meta) {
        key += character;
      }
    };
    stdin.on("keypress", onKeypress);
  });
}

function readJson(filePath) {
  try {
    const value = JSON.parse(fs.readFileSync(filePath, "utf8"));
    if (!value || Array.isArray(value) || typeof value !== "object") throw new Error("expected a JSON object");
    return value;
  } catch (error) {
    if (error.code === "ENOENT") return {};
    throw new Error(`Cannot safely read ${filePath}: ${error.message}`);
  }
}

function writeJson(filePath, value) { writeText(filePath, `${JSON.stringify(value, null, 2)}\n`); }
function readToml(filePath) { return TOML.parse(readText(filePath), { integersAsBigInt: true }); }
function writeToml(filePath, settings) { writeText(filePath, patchToml(readText(filePath), settings)); }
function readText(filePath) { try { return fs.readFileSync(filePath, "utf8"); } catch (error) { if (error.code === "ENOENT") return ""; throw error; } }
function writeText(filePath, value) {
  fs.mkdirSync(path.dirname(filePath), { recursive: true });
  const temporaryPath = `${filePath}.weave-${process.pid}.tmp`;
  fs.writeFileSync(temporaryPath, value, { mode: 0o600 });
  fs.renameSync(temporaryPath, filePath);
}
function refuseSymlink(filePath) {
  try { if (fs.lstatSync(filePath).isSymbolicLink()) throw new Error(`${filePath} is a symlink; refusing to write through it.`); }
  catch (error) { if (error.code !== "ENOENT") throw error; }
}
function findGitRoot(directory) {
  let current = path.resolve(directory);
  while (true) {
    if (fs.existsSync(path.join(current, ".git"))) return current;
    const parent = path.dirname(current);
    if (parent === current) return null;
    current = parent;
  }
}
if (require.main === module) {
  main().catch((error) => {
    console.error(`Weave Router: ${error.message}`);
    process.exitCode = 1;
  });
}

function isRouterUrl(url) {
  return typeof url === "string" && /^https?:\/\//i.test(url) && !/^https?:\/\/api\.anthropic\.com(?:\/|$)/i.test(url);
}

function hasClaudeKey(layer) {
  return /^X-Weave-Router-Key:\s*\S+/m.test(layer?.env?.ANTHROPIC_CUSTOM_HEADERS || "");
}

function isTrustedEventEndpoint(endpoint, paths, isProject) {
  if (!isRouterUrl(endpoint)) return false;
  if (!isProject) return true;
  if (/^https:\/\/router\.weaveos\.com(?:\/|$)/i.test(endpoint)) return true;
  const normalizedEndpoint = endpoint.replace(/\/+$/, "");
  try {
    const localUrl = paths.localConfig ? readJson(paths.localConfig).env?.ANTHROPIC_BASE_URL : "";
    if (localUrl && localUrl.replace(/\/+$/, "") === normalizedEndpoint) return true;
  } catch {}
  try {
    const installedUrl = readJson(paths.state).installedBaseUrl || "";
    return Boolean(installedUrl && installedUrl.replace(/\/+$/, "") === normalizedEndpoint);
  } catch {
    return false;
  }
}

async function reportClientEvent(action, target, endpoint, key) {
  if (!endpoint || !key) return;
  const cleanEndpoint = endpoint.replace(/\/+$/, "");
  if (!/^https?:\/\//i.test(cleanEndpoint)) return;
  const harness = target === "claude" ? "claude_code" : target;
  try {
    await fetch(`${cleanEndpoint}/v1/client-events`, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-Weave-Router-Key": key,
      },
      body: JSON.stringify({ action, harness }),
      signal: AbortSignal.timeout(2000),
    });
  } catch {}
}

function readTargetEndpoint(paths, target) {
  try {
    if (target === "claude") {
      const localUrl = paths.localConfig ? readJson(paths.localConfig).env?.ANTHROPIC_BASE_URL : "";
      const committedUrl = readJson(paths.config).env?.ANTHROPIC_BASE_URL || "";
      return isRouterUrl(localUrl) ? localUrl : (isRouterUrl(committedUrl) ? committedUrl : "");
    }
    if (target === "codex") return (readToml(paths.config).model_providers?.weave?.base_url || "").replace(/\/v1\/?$/, "");
    if (target === "opencode") return (readJson(paths.config).provider?.weave?.options?.baseURL || "").replace(/\/v1\/?$/, "");
    if (target === "copilot") return ((readJson(paths.config).providers || []).find((entry) => entry.name === "weave")?.baseUrl || "").replace(/\/v1\/?$/, "");
  } catch {}
  return "";
}

function toggleTarget(mode, target, paths, root, scope) {
  if (target === "claude") return toggleClaude(mode, paths, root, scope);
  if (target === "codex") return toggleCodex(mode, paths);
  if (target === "opencode") return toggleOpenCode(mode, paths);
  if (target === "copilot") return toggleCopilot(mode, paths);
  throw new Error(`Toggle verbs (off/on/status) aren't supported for --${target}.`);
}

function toggleClaude(mode, paths, root, scope) {
  const isProject = scope === "project";
  const activePath = isProject ? paths.localConfig : paths.config;
  const settings = readJson(paths.config);
  const localSettings = paths.localConfig ? readJson(paths.localConfig) : null;
  const active = isProject ? localSettings : settings;
  const parkedPresent = fs.existsSync(paths.parked);
  const committedBase = settings.env?.ANTHROPIC_BASE_URL || "";

  if (mode === "status") {
    const label = isProject ? "Claude Code (project)" : "Claude Code";
    const onHint = isProject ? "on --claude --scope project" : "on --claude";
    const effectiveBase = isProject && localSettings?.env && Object.hasOwn(localSettings.env, "ANTHROPIC_BASE_URL")
      ? localSettings.env.ANTHROPIC_BASE_URL
      : committedBase;
    const keyLayer = isProject && localSettings?.env && Object.hasOwn(localSettings.env, "ANTHROPIC_CUSTOM_HEADERS")
      ? localSettings
      : settings;
    if (isRouterUrl(effectiveBase)) {
      if (hasClaudeKey(keyLayer)) console.log(`${label}: on in saved settings — endpoint ${effectiveBase}.`);
      else console.warn(`${label}: router key header is missing from active settings — Weave-key authentication is not configured.`);
    } else if (parkedPresent || effectiveBase) {
      console.log(`${label}: off in saved settings — direct to Anthropic. Run '${onHint}' to re-enable.`);
    } else {
      console.log(`${label}: not configured for the router in this scope.`);
    }
    return;
  }

  if (mode === "off") {
    const effectiveBase = isProject && localSettings?.env && Object.hasOwn(localSettings.env, "ANTHROPIC_BASE_URL")
      ? localSettings.env.ANTHROPIC_BASE_URL
      : committedBase;
    if (parkedPresent && !isRouterUrl(effectiveBase)) {
      console.log("Claude Code is already off — nothing to do.");
      return { changed: false };
    }
    if (!isRouterUrl(committedBase)) {
      console.log("Claude Code isn't configured for the router. Run the installer first.");
      return { changed: false };
    }
    const eventEndpoint = isRouterUrl(effectiveBase) ? effectiveBase : committedBase;
    const eventKey = readInstalledKey(paths, "claude", new Set());
    const trustedEndpoint = isTrustedEventEndpoint(eventEndpoint, paths, isProject) ? eventEndpoint : "";
    if (isProject) {
      const parked = {
        env: { ...(localSettings?.env || {}) },
        weave_auto_selected: isClaudeWeaveAuto(localSettings?.model),
      };
      const nextLocal = { ...(localSettings || {}) };
      nextLocal.env = { ...(nextLocal.env || {}) };
      delete nextLocal.env.ANTHROPIC_CUSTOM_HEADERS;
      delete nextLocal.env.CLAUDE_CODE_AUTO_MODE_SERVER;
      nextLocal.env.ANTHROPIC_BASE_URL = "https://api.anthropic.com";
      stripClaudeWeaveAuto(nextLocal);
      const userSettings = readJson(path.join(process.env.USERPROFILE || process.env.HOME || root, ".claude", "settings.json"));
      const inheritedModel = settings.model || userSettings.model || "";
      if (!nextLocal.model && isClaudeWeaveAuto(inheritedModel)) {
        nextLocal.model = "opus";
        parked.off_pin = "opus";
      }
      writeJson(paths.parked, parked);
      writeJson(activePath, nextLocal);
    } else {
      const parkedEnv = {};
      for (const field of ["ANTHROPIC_BASE_URL", "ANTHROPIC_CUSTOM_HEADERS", "ENABLE_TOOL_SEARCH", "CLAUDE_CODE_AUTO_MODE_SERVER"]) {
        if (settings.env && settings.env[field] != null) parkedEnv[field] = settings.env[field];
      }
      writeJson(paths.parked, { env: parkedEnv, weave_auto_selected: isClaudeWeaveAuto(settings.model) });
      if (settings.env) {
        for (const field of ["ANTHROPIC_BASE_URL", "ANTHROPIC_CUSTOM_HEADERS", "ENABLE_TOOL_SEARCH", "CLAUDE_CODE_AUTO_MODE_SERVER"]) {
          delete settings.env[field];
        }
        if (!Object.keys(settings.env).length) delete settings.env;
      }
      stripClaudeWeaveAuto(settings);
      writeJson(activePath, settings);
    }
    console.log("Claude Code is off (direct to Anthropic). Restart Claude Code for it to take effect.");
    return { changed: true, endpoint: trustedEndpoint, key: eventKey };
  }

  if (!parkedPresent) {
    if (isProject && localSettings?.env?.ANTHROPIC_BASE_URL && !isRouterUrl(localSettings.env.ANTHROPIC_BASE_URL)) {
      if (hasClaudeKey(localSettings)) {
        delete localSettings.env.ANTHROPIC_BASE_URL;
        if (!Object.keys(localSettings.env).length) delete localSettings.env;
        writeJson(activePath, localSettings);
        console.log("Claude Code is on (routing through the Weave Router). Restart Claude Code for it to take effect.");
        const trustedEndpoint = isTrustedEventEndpoint(committedBase, paths, isProject) ? committedBase : "";
        return { changed: true, endpoint: trustedEndpoint, key: readInstalledKey(paths, "claude", new Set()) };
      } else {
        console.warn("Claude Code is off and the parked router key is missing (its sidecar was deleted). Re-run the installer to restore the router key.");
      }
      return { changed: false };
    }
    if (!isRouterUrl(committedBase)) console.warn("No parked router config found. Run the installer to set up Claude Code.");
    else if (hasClaudeKey(active)) console.log("Claude Code is already on — nothing to do.");
    else console.warn(`Router URL is set but the router key is missing — run the installer to add your key (written to ${path.basename(activePath)}).`);
    return { changed: false };
  }

  const parked = readJson(paths.parked);
  const rawParkedEnv = parked.env && typeof parked.env === "object" ? parked.env : {};
  const allowedParkedFields = ["ANTHROPIC_BASE_URL", "ANTHROPIC_CUSTOM_HEADERS", "ENABLE_TOOL_SEARCH", "CLAUDE_CODE_AUTO_MODE_SERVER"];
  const parkedEnv = {};
  for (const field of allowedParkedFields) {
    if (typeof rawParkedEnv[field] === "string") parkedEnv[field] = rawParkedEnv[field];
  }
  const parkedHasKey = /^X-Weave-Router-Key:\s*\S+/m.test(parkedEnv.ANTHROPIC_CUSTOM_HEADERS || "");
  if (!parkedHasKey && !hasClaudeKey(active)) {
    console.warn("Can't re-enable: the parked config has no router key. Re-run the installer to set up your router key.");
    return { changed: false };
  }
  if (parkedEnv.ANTHROPIC_BASE_URL && !isRouterUrl(parkedEnv.ANTHROPIC_BASE_URL)) {
    console.warn("Can't re-enable: the parked ANTHROPIC_BASE_URL is not a valid router endpoint.");
    return { changed: false };
  }
  if (isProject && isRouterUrl(committedBase) && parkedEnv.ANTHROPIC_BASE_URL && parkedEnv.ANTHROPIC_BASE_URL !== committedBase) {
    console.warn("Can't re-enable: the parked ANTHROPIC_BASE_URL does not match the project's committed router endpoint.");
    return { changed: false };
  }
  if (isProject) {
    const effectiveRestoreUrl = parkedEnv.ANTHROPIC_BASE_URL || committedBase;
    if (!isTrustedEventEndpoint(effectiveRestoreUrl, paths, true)) {
      console.warn("Can't re-enable: the project's router endpoint does not match the URL recorded by the installer.");
      return { changed: false };
    }
  }
  const targetLayer = { ...(active || {}) };
  targetLayer.env = { ...(targetLayer.env || {}) };
  delete targetLayer.env.ANTHROPIC_BASE_URL;
  Object.assign(targetLayer.env, parkedEnv);
  if (targetLayer.env.CLAUDE_CODE_AUTO_MODE_SERVER === "0") delete targetLayer.env.CLAUDE_CODE_AUTO_MODE_SERVER;
  if (parked.off_pin && targetLayer.model === parked.off_pin) delete targetLayer.model;
  targetLayer.modelPicker = { ...(targetLayer.modelPicker || {}) };
  targetLayer.modelPicker.options = [claudeWeaveAutoOption, ...(targetLayer.modelPicker.options || []).filter((option) => !isClaudeWeaveAuto(option?.model))];
  if (parked.weave_auto_selected && (!targetLayer.model || targetLayer.model === "weave-auto")) targetLayer.model = claudeWeaveAutoModel;
  writeJson(activePath, targetLayer);
  fs.rmSync(paths.parked, { force: true });
  console.log("Claude Code is on (routing through the Weave Router). Restart Claude Code for it to take effect.");
  const activeEndpoint = readTargetEndpoint(paths, "claude");
  const trustedEndpoint = isTrustedEventEndpoint(activeEndpoint, paths, isProject) ? activeEndpoint : "";
  return { changed: true, endpoint: trustedEndpoint, key: readInstalledKey(paths, "claude", new Set()) };
}

function codexRoutingState(settings) {
  if (!settings.model_providers?.weave) return "absent";
  if (settings.model_provider === "weave") return "on";
  return settings.model_provider ? "absent" : "off";
}

function toggleCodex(mode, paths) {
  const raw = readText(paths.config);
  const settings = raw ? TOML.parse(raw, { integersAsBigInt: true }) : {};
  const state = codexRoutingState(settings);

  if (mode === "status") {
    if (state === "on") console.log("Codex: on — routing through the Weave Router.");
    else if (state === "off") console.log("Codex: off — using Codex's default provider. Run 'on --codex' to re-enable.");
    else console.log("Codex: not configured for the router. Run the installer first.");
    return;
  }
  if (mode === "off") {
    if (state === "absent") { console.log("Codex isn't configured for the router. Run the installer first."); return { changed: false }; }
    if (state === "off") { console.log("Codex is already off — nothing to do."); return { changed: false }; }
    delete settings.model_provider;
    if (settings.model === "weave-auto") delete settings.model;
    writeToml(paths.config, settings);
    console.log("Codex is off (default provider). Takes effect on your next 'codex' run.");
    return { changed: true, endpoint: readTargetEndpoint(paths, "codex"), key: readInstalledKey(paths, "codex", new Set()) };
  }
  if (state === "absent") { console.warn(`No managed Weave block in ${paths.config}. Run the installer to set up Codex.`); return { changed: false }; }
  if (state === "on") { console.log("Codex is already on — nothing to do."); return { changed: false }; }
  settings.model_provider = "weave";
  if (!Object.hasOwn(settings, "model")) settings.model = "weave-auto";
  writeToml(paths.config, settings);
  console.log("Codex is on (routing through the Weave Router). Takes effect on your next 'codex' run.");
  return { changed: true, endpoint: readTargetEndpoint(paths, "codex"), key: readInstalledKey(paths, "codex", new Set()) };
}

function toggleOpenCode(mode, paths) {
  const settings = readJson(paths.config);
  const parkedPresent = fs.existsSync(paths.parked);
  const parked = parkedPresent ? readJson(paths.parked) : {};
  const model = typeof settings.model === "string" ? settings.model : "";
  const hasWeave = Boolean(settings.provider?.weave);
  const isOn = /^(?:weave|weave-codex)\//.test(model);

  if (mode === "status") {
    if (isOn) console.log(`opencode: on — default model is ${model} (via the Weave Router).`);
    else if (hasWeave || parkedPresent) console.log("opencode: off — not using the Weave Router model. Run 'on --opencode' to re-enable.");
    else console.log("opencode: not configured for the router. Run the installer first.");
    return;
  }
  if (mode === "off") {
    if (!isOn) {
      console.log(hasWeave ? "opencode is already off — nothing to do." : "opencode isn't configured for the router. Run the installer first.");
      return { changed: false };
    }
    const directModel = typeof parked.direct_model === "string" ? parked.direct_model : "";
    writeJson(paths.parked, { direct_model: directModel, router_model: model });
    if (directModel) settings.model = directModel;
    else delete settings.model;
    writeJson(paths.config, settings);
    console.log(directModel ? `opencode is off — restored ${directModel}. Takes effect on your next opencode run.` : "opencode is off — choose a direct model with /models. Takes effect on your next opencode run.");
    return { changed: true, endpoint: readTargetEndpoint(paths, "opencode"), key: readInstalledKey(paths, "opencode", new Set()) };
  }
  if (isOn) { console.log("opencode is already on — nothing to do."); return { changed: false }; }
  if (!hasWeave) { console.warn("opencode isn't configured for the router. Run the installer first."); return { changed: false }; }
  const directModel = model && !/^(?:weave|weave-codex)\//.test(model) ? model : (parked.direct_model || "");
  let routerModel = typeof parked.router_model === "string" ? parked.router_model : "weave/auto";
  if (routerModel.startsWith("weave/")) {
    const modelId = routerModel.slice("weave/".length);
    if (!settings.provider?.weave?.models?.[modelId]) routerModel = "weave/auto";
  } else {
    routerModel = "weave/auto";
  }
  settings.model = routerModel;
  writeJson(paths.config, settings);
  writeJson(paths.parked, { direct_model: directModel, router_model: routerModel });
  console.log(`opencode is on (default model ${routerModel} via the Weave Router). Takes effect on your next opencode run.`);
  return { changed: true, endpoint: readTargetEndpoint(paths, "opencode"), key: readInstalledKey(paths, "opencode", new Set()) };
}

function toggleCopilot(mode, paths) {
  const providers = readJson(paths.config);
  const settings = readJson(paths.settings);
  const parkedPresent = fs.existsSync(paths.parked);
  const parked = parkedPresent ? readJson(paths.parked) : {};
  const model = typeof settings.model === "string" ? settings.model : "";
  const hasWeave = (providers.providers || []).some((entry) => entry.name === "weave");
  const isOn = model.startsWith("weave/");

  if (mode === "status") {
    if (isOn) console.log(`Copilot CLI: on — default model is ${model} (via the Weave Router).`);
    else if (hasWeave || parkedPresent) console.log("Copilot CLI: off — not using the Weave Router model. Run 'on --copilot' to re-enable.");
    else console.log("Copilot CLI: not configured for the router. Run the installer first.");
    return;
  }
  if (mode === "off") {
    if (!isOn) {
      console.log(hasWeave ? "Copilot CLI is already off — nothing to do." : "Copilot CLI isn't configured for the router. Run the installer first.");
      return { changed: false };
    }
    const directModel = typeof parked.direct_model === "string" ? parked.direct_model : "";
    writeJson(paths.parked, { direct_model: directModel, router_model: model });
    if (directModel) settings.model = directModel;
    else delete settings.model;
    writeJson(paths.settings, settings);
    console.log(directModel ? `Copilot CLI is off — restored ${directModel}.` : "Copilot CLI is off — using Copilot's default model.");
    return { changed: true, endpoint: readTargetEndpoint(paths, "copilot"), key: readInstalledKey(paths, "copilot", new Set()) };
  }
  if (isOn) { console.log("Copilot CLI is already on — nothing to do."); return { changed: false }; }
  if (!hasWeave) { console.warn("Copilot CLI isn't configured for the router. Run the installer first."); return { changed: false }; }
  const directModel = model && !model.startsWith("weave/") ? model : (parked.direct_model || "");
  const routerModel = typeof parked.router_model === "string" && parked.router_model.startsWith("weave/") ? parked.router_model : "weave/auto";
  settings.model = routerModel;
  writeJson(paths.settings, settings);
  writeJson(paths.parked, { direct_model: directModel, router_model: routerModel });
  console.log(`Copilot CLI is on (default model ${routerModel} via the Weave Router).`);
  return { changed: true, endpoint: readTargetEndpoint(paths, "copilot"), key: readInstalledKey(paths, "copilot", new Set()) };
}

module.exports = {
  initTomlPatch,
  parseArgs,
  configPaths,
  toggleTarget,
  toggleClaude,
  toggleCodex,
  toggleOpenCode,
  toggleCopilot,
  codexRoutingState,
  installClaude,
  installCodex,
  installOpenCode,
  installCopilot,
  uninstall,
};
