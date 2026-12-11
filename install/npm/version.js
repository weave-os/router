// Purpose: one source of truth for the `--version` / `-V` line, shared by
// bin.js and windows.js. install.sh mirrors the same shape in bash so a
// `curl | sh` copy prints the identical string.
//
// Line shape: `<package> <version> (<commit> <built-date>)`, e.g.
//   @weave-os/router 0.2.44 (3a67afbf 2026-12-11)
//
// Build-stamp precedence:
//   1. build-info.json beside this module — written by the npm prepack hook,
//      so a published tarball carries the commit and date it was built from.
//   2. git in the checkout — this module lives at install/npm/, so `git`
//      walks up to the repo root. A dev running from a checkout gets the
//      current HEAD even though no build ran.
//   3. no stamp — a bare copy with neither build-info.json nor git prints just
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

function fromGit() {
  const run = (args) => {
    try {
      return execFileSync("git", args, {
        cwd: __dirname,
        encoding: "utf8",
        stdio: ["ignore", "pipe", "ignore"],
      }).trim();
    } catch {
      return "";
    }
  };
  return { commit: run(["rev-parse", "--short", "HEAD"]), builtAt: run(["show", "-s", "--format=%cs", "HEAD"]) };
}

// buildInfo returns the commit and build date with whichever fields are
// knowable (build-info.json first, then a git checkout, else empty strings).
function buildInfo() {
  const info = fromBuildInfo();
  let { commit = "", builtAt = "" } = info;
  if (!commit || !builtAt) {
    const git = fromGit();
    commit = commit || git.commit;
    builtAt = builtAt || git.builtAt;
  }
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
