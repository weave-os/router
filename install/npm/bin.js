#!/usr/bin/env node
// Thin wrapper that runs install.sh with the user's arguments. The canonical
// no-argument command opens the hosted setup page instead.

const { spawnSync } = require("node:child_process");
const { existsSync, readFileSync } = require("node:fs");
const path = require("node:path");

const args = process.argv.slice(2);
const packageMetadata = JSON.parse(readFileSync(path.join(__dirname, "package.json"), "utf8"));
const packageName = packageMetadata.name;
const packageVersion = packageMetadata.version;
const { buildInfo, versionLine } = require("./version.js");
// Memoized so the git fallback in buildInfo() runs at most once, and only when
// install.sh actually needs the stamp (a `--version` handoff). The published
// tarball carries build-info.json, so this is a single file read there.
let cachedEnv;
function installerEnv() {
  if (cachedEnv) return cachedEnv;
  const { commit, builtAt } = buildInfo();
  cachedEnv = {
    ...process.env,
    WEAVE_ROUTER_NPM_PACKAGE: packageName,
    WEAVE_ROUTER_NPM_VERSION: packageVersion,
    WEAVE_ROUTER_NPM_COMMIT: commit,
    WEAVE_ROUTER_NPM_BUILT: builtAt,
  };
  return cachedEnv;
}

const defaultEntrypointURL = "https://app.weaveos.com/start";

if (packageName === "@weave-os/router" && args.length === 0) {
  openDefaultEntrypoint(defaultEntrypointURL);
  process.exit(0);
}

if (packageName === "@workweave/router") {
  console.error(
    "warning: @workweave/router is deprecated; use @weave-os/router instead (npx @weave-os/router).",
  );
}

// --version is answered here, before any bash/Windows dispatch, so it works
// everywhere the package runs and never triggers a network or key check.
// Shape: `@weave-os/router 0.2.44 (3a67afbf 2026-12-11)`.
if (args.includes("--version") || args.includes("-V")) {
  console.log(versionLine(packageName));
  process.exit(0);
}

if (args.includes("--app")) {
  if (args.includes("--vscode")) {
    console.error("Weave Router: Pass either --app or --vscode, not both.");
    process.exit(1);
  }
  const copilotApp = spawnSync(process.execPath, [path.join(__dirname, "copilot-app.js"), ...args], { stdio: "inherit" });
  if (copilotApp.error) console.error("Weave Router:", copilotApp.error.message);
  process.exit(copilotApp.status ?? 1);
}

if (args.includes("--vscode")) {
  try {
    require("./vscode.js").setupVSCode(args);
  } catch (error) {
    console.error("Weave Router:", error.message);
    process.exit(1);
  }
  process.exit(0);
}

const uninstallIdx = args.indexOf("--uninstall");
const isUninstall = uninstallIdx !== -1;
if (isUninstall) args.splice(uninstallIdx, 1);

const scriptName = isUninstall ? "uninstall.sh" : "install.sh";
const script = path.join(__dirname, scriptName);

if (!existsSync(script)) {
  console.error(
    `Weave Router: ${scriptName} missing from package — report it at https://github.com/weave-os/router/issues`,
  );
  process.exit(1);
}

if (process.platform === "win32") {
  const bash = pickBash();
  if (bash) {
    const bashResult = spawnSync(bash, [script, ...args], {
      stdio: "inherit",
      env: installerEnv(),
    });
    if (bashResult.error) {
      console.error("Weave Router:", bashResult.error.message);
      process.exit(1);
    }
    process.exit(bashResult.status ?? 1);
  }

  const windowsInstaller = path.join(__dirname, "windows.js");
  if (!existsSync(windowsInstaller)) {
    console.error("Weave Router: native Windows installer missing from package.");
    process.exit(1);
  }
  console.log("Git Bash was not found; using the native Windows installer.");
  const installerResult = spawnSync(process.execPath, [windowsInstaller, ...(isUninstall ? ["--uninstall"] : []), ...args], {
    stdio: "inherit",
    env: installerEnv(),
  });
  if (installerResult.error) {
    console.error("Weave Router:", installerResult.error.message);
    process.exit(1);
  }
  process.exit(installerResult.status ?? 1);
}

const bash = pickBash();
if (!bash) {
  console.error(
    "Weave Router: bash is required. On Windows install Git Bash or run inside WSL.",
  );
  process.exit(1);
}

const unixBashResult = spawnSync(bash, [script, ...args], {
  stdio: "inherit",
  env: installerEnv(),
});

if (unixBashResult.error) {
  console.error("Weave Router:", unixBashResult.error.message);
  process.exit(1);
}
process.exit(unixBashResult.status ?? 1);

function pickBash() {
  if (process.platform !== "win32") return "bash";
  const bashCandidates = [
    process.env.SHELL,
    "C:\\Program Files\\Git\\bin\\bash.exe",
    "C:\\Program Files (x86)\\Git\\bin\\bash.exe",
    ...String(process.env.PATH || "").split(path.delimiter).map((directory) => path.join(directory, "bash.exe")),
  ].filter(Boolean);
  return bashCandidates.find((candidate) => existsSync(candidate) && isGitBash(candidate)) || null;
}

function isGitBash(executable) {
  const probe = spawnSync(executable, ["--noprofile", "--norc", "-c", "uname -s"], {
    encoding: "utf8",
    timeout: 3000,
    windowsHide: true,
    stdio: ["ignore", "pipe", "ignore"],
    env: { ...process.env, BASH_ENV: "" },
  });
  return probe.status === 0 && /^(?:MINGW|MSYS)/.test(probe.stdout.trim());
}

function openDefaultEntrypoint(url) {
  console.log(`Weave Router: opening ${url} in your browser to get your key and finish setup.`);
  console.log("Already have a key? Run npx @weave-os/router --claude (or --codex, --opencode, --pi).");
  console.log("All options: npx @weave-os/router --help");
  const opener = process.platform === "darwin"
    ? ["open", [url]]
    : process.platform === "win32"
      ? ["cmd.exe", ["/c", "start", "", url]]
      : ["xdg-open", [url]];
  const result = spawnSync(opener[0], opener[1], { stdio: "ignore" });
  if (result.error || result.status !== 0) {
    console.log(`Couldn't open a browser. Open ${url} to get started.`);
  }
}
