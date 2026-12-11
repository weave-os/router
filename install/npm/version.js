// Purpose: one source of truth for the `--version` / `-V` line, shared by
// bin.js and windows.js. install.sh mirrors the same shape in bash so a
// `curl | sh` copy prints the identical string.
//
// Line shape: `<package> <version> (<commit> <built-date>)`, e.g.
//   @weave-os/router 0.2.44 (3a67afbf 2026-12-11)
//
// Build-stamp precedence:
//   1. git, but only when the repo actually tracks this module — this module
//      lives at install/npm/, so `git` walks up to the repo root and a dev
//      checkout reports the live HEAD. A checkout that moved past a leftover
//      packed build-info.json must not report the stale packed revision, so
//      git wins when it owns the file.
//   2. build-info.json beside this module — written by the npm prepack hook,
//      so a published tarball (no git) carries the commit and date it was
//      built from.
//   3. no stamp — a bare copy with neither git nor build-info.json prints just
//      `<package> <version>` rather than an empty `()`.
const { execFileSync } = require("node:child_process");
const { existsSync, readFileSync } = require("node:fs");
const path = require("node:path");

const packageMetadata = JSON.parse(readFileSync(path.join(__dirname, "package.json"), "utf8"));

function fromBuildInfo() {
  const file = path.join(__dirname, "build-info.json");
  if (!existsSync(file)) return {};
  try {
    const info = JSON.parse(readFileSync(file, "utf8"));
    return { commit: info.commit || "", builtAt: info.builtAt || "" };
  } catch {
    return {};
  }
}

function gitRun(args) {
  try {
    return execFileSync("git", args, {
      cwd: __dirname,
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
    }).trim();
  } catch {
    return "";
  }
}

function fromGit() {
  // Require git to actually own this module before trusting HEAD. `cwd` alone
  // proves nothing: an exported copy with GIT_DIR/GIT_WORK_TREE pointing at
  // another checkout would otherwise report that checkout's hash.
  if (gitRun(["ls-files", "--error-unmatch", "--", "version.js"]) !== "version.js") return {};
  return { commit: gitRun(["rev-parse", "--short", "HEAD"]), builtAt: gitRun(["show", "-s", "--format=%cs", "HEAD"]) };
}

// buildInfo returns the commit and build date with whichever fields are
// knowable (an owned git checkout first, then build-info.json, else empty
// strings).
function buildInfo() {
  const git = fromGit();
  const info = fromBuildInfo();
  const commit = git.commit || info.commit || "";
  const builtAt = git.builtAt || info.builtAt || "";
  return { commit, builtAt };
}

// versionLine renders the full `--version` output. `name` defaults to this
// package's name but the legacy mirror passes its own so the line still names
// the package the user actually ran.
function versionLine(name = packageMetadata.name) {
  const { commit, builtAt } = buildInfo();
  const stamp = [commit, builtAt].filter(Boolean).join(" ");
  return stamp ? `${name} ${packageMetadata.version} (${stamp})` : `${name} ${packageMetadata.version}`;
}

module.exports = {
  packageName: packageMetadata.name,
  packageVersion: packageMetadata.version,
  buildInfo,
  versionLine,
};
