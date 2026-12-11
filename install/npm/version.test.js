// Cover the `--version` / `-V` line shared by bin.js, windows.js and
// install.sh: the format a published tarball prints, the build-info.json
// precedence, and that the flag is answered before any install/network path.
const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { test } = require("node:test");

const packageDirectory = __dirname;
const { versionLine } = require("./version.js");
const packageVersion = JSON.parse(fs.readFileSync(path.join(packageDirectory, "package.json"), "utf8")).version;

// `<name> <semver> (<commit> <built-date>)`, e.g.
// `@weave-os/router 0.2.44 (3a67afbf 2026-12-11)`.
const LINE_RE = /^@[\w/-]+ \d+\.\d+\.\d+ \([0-9a-f]{7,} \d{4}-\d{2}-\d{2}\)$/;

test("versionLine renders the documented one-line shape", () => {
  const line = versionLine();
  assert.match(line, LINE_RE);
  assert.ok(line.startsWith(`@weave-os/router ${packageVersion} (`), line);
});

test("versionLine keeps the name it is given (legacy mirror)", () => {
  const line = versionLine("@workweave/router");
  assert.ok(line.startsWith("@workweave/router "), line);
  assert.match(line, LINE_RE);
});

test("bin.js answers --version and -V with the same formatted line", () => {
  const long = execFileSync(process.execPath, [path.join(packageDirectory, "bin.js"), "--version"], { encoding: "utf8" }).trim();
  const short = execFileSync(process.execPath, [path.join(packageDirectory, "bin.js"), "-V"], { encoding: "utf8" }).trim();
  assert.match(long, LINE_RE);
  assert.equal(short, long);
});

// A bare copy with no build-info.json and no git must drop the parenthetical
// rather than print an empty `()`. Copy version.js next to a package.json and
// run it from a directory outside any repo.
test("a copy with no stamp falls back to `<name> <version>`", () => {
  const sandbox = fs.mkdtempSync(path.join(os.tmpdir(), "weave-version-"));
  try {
    fs.copyFileSync(path.join(packageDirectory, "package.json"), path.join(sandbox, "package.json"));
    fs.copyFileSync(path.join(packageDirectory, "version.js"), path.join(sandbox, "version.js"));
    const line = execFileSync(process.execPath, ["-e", "process.stdout.write(require(process.argv[1]).versionLine())", path.join(sandbox, "version.js")], {
      encoding: "utf8",
      // GIT_DIR here makes rev-parse fail even though os.tmpdir() is usually
      // outside a repo, so the test does not depend on the host's cwd.
      env: { ...process.env, GIT_DIR: path.join(sandbox, "definitely-not-a-repo") },
    });
    assert.equal(line, `@weave-os/router ${packageVersion}`);
  } finally {
    fs.rmSync(sandbox, { recursive: true, force: true });
  }
});

// build-info.json wins over git: a published tarball must report the commit it
// was packed from, not whatever repo happens to contain it.
test("build-info.json supplies the stamp when present", () => {
  const sandbox = fs.mkdtempSync(path.join(os.tmpdir(), "weave-version-"));
  try {
    fs.copyFileSync(path.join(packageDirectory, "package.json"), path.join(sandbox, "package.json"));
    fs.copyFileSync(path.join(packageDirectory, "version.js"), path.join(sandbox, "version.js"));
    fs.writeFileSync(path.join(sandbox, "build-info.json"), JSON.stringify({ commit: "deadbee", builtAt: "2025-01-02" }));
    const line = execFileSync(process.execPath, ["-e", "process.stdout.write(require(process.argv[1]).versionLine())", path.join(sandbox, "version.js")], {
      encoding: "utf8",
      env: { ...process.env, GIT_DIR: path.join(sandbox, "definitely-not-a-repo") },
    });
    assert.equal(line, `@weave-os/router ${packageVersion} (deadbee 2025-01-02)`);
  } finally {
    fs.rmSync(sandbox, { recursive: true, force: true });
  }
});
