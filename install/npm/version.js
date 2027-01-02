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
//      an owning checkout wins.
//   2. build-info.json beside this module — written by the npm prepack hook so
//      a published tarball carries the commit and date it was built from. It is
//      authoritative when present: a copy that shares a repo with the consumer
//      project (installed under node_modules/, or unpacked into a checkout) must
//      not fall through to a discovered enclosing repo's HEAD. Both fields come
//      from this file, never mixed with git from elsewhere.
//   3. no stamp — a copy with neither an owning checkout nor build-info.json
//      prints just `<package> <version>` rather than an empty `()`.
const { execFileSync } = require("node:child_process");
const { existsSync, readFileSync } = require("node:fs");
const path = require("node:path");

const packageMetadata = JSON.parse(readFileSync(path.join(__dirname, "package.json"), "utf8"));

// Git reads GIT_DIR/GIT_WORK_TREE/etc. from the environment, so a copy that
// shares the consumer's shell would otherwise be pointed at an unrelated
// checkout. GIT_CEILING_DIRECTORIES is cleared too: an inherited ceiling
// between this module and the repo root would stop discovery and make a valid
// checkout look unowned. Drop them all and let `-C __dirname` discover the repo.
const GIT_ENV = { ...process.env };
for (const key of ["GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_COMMON_DIR", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CEILING_DIRECTORIES"]) {
  delete GIT_ENV[key];
}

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
      env: GIT_ENV,
    }).trim();
  } catch {
    return "";
  }
}

function fromGit() {
  // Require git to own this module at the installer's canonical path before
  // trusting HEAD. A plain `ls-files` is not enough: an installed copy under
  // node_modules/, or an extracted tarball inside another repo, can be tracked
  // at a different path, and would then report that repo's HEAD as this build's
  // revision. --full-name pins the path so only the real source checkout counts.
  // Ask about package.json (not version.js) so the guard is byte-for-byte the
  // same path install.sh's installer_repo_owns and copy-installer.js check.
  if (gitRun(["ls-files", "--error-unmatch", "--full-name", "--", "package.json"]) !== "install/npm/package.json") return {};
  return { commit: gitRun(["rev-parse", "--short", "HEAD"]), builtAt: gitRun(["show", "-s", "--format=%cs", "HEAD"]) };
}

// buildInfo returns the commit and build date from a single source, so a
// tarball's commit is never paired with a date from a different repo. An owning
// git checkout wins; otherwise build-info.json is authoritative (including its
// empty fields), and neither source is consulted if the other applies.
function buildInfo() {
  const git = fromGit();
  if (git.commit || git.builtAt) return { commit: git.commit || "", builtAt: git.builtAt || "" };
  return fromBuildInfo();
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
