// Cover the `--version` / `-V` line shared by bin.js, windows.js and
// install.sh: the format a published tarball prints, the git-vs-build-info
// precedence, the git-ownership guard, and that the flag is answered before
// any install/network path.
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

// A published tarball has no git, so it reports the packed build-info.json.
test("build-info.json supplies the stamp when git is absent", () => {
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

// Build a throwaway repo that owns version.js at the installer's canonical path
// (install/npm/version.js), returning the module path and its HEAD.
function ownedCheckout() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "weave-owned-"));
  const moduleDir = path.join(dir, "install", "npm");
  fs.mkdirSync(moduleDir, { recursive: true });
  fs.copyFileSync(path.join(packageDirectory, "package.json"), path.join(moduleDir, "package.json"));
  fs.copyFileSync(path.join(packageDirectory, "version.js"), path.join(moduleDir, "version.js"));
  execFileSync("git", ["init", "-q"], { cwd: dir });
  execFileSync("git", ["add", "."], { cwd: dir });
  execFileSync("git", ["-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init"], { cwd: dir });
  const commit = execFileSync("git", ["rev-parse", "--short", "HEAD"], { cwd: dir, encoding: "utf8" }).trim();
  const builtAt = execFileSync("git", ["show", "-s", "--format=%cs", "HEAD"], { cwd: dir, encoding: "utf8" }).trim();
  return { dir, module: path.join(moduleDir, "version.js"), commit, builtAt };
}

// git wins over a leftover build-info.json: a checkout that moved past the
// packed revision must report its own HEAD, not the stale pack stamp.
test("an owned checkout outranks a stale build-info.json", () => {
  const owned = ownedCheckout();
  try {
    fs.writeFileSync(path.join(owned.dir, "install", "npm", "build-info.json"), JSON.stringify({ commit: "deadbee", builtAt: "2020-01-01" }));
    const line = execFileSync(process.execPath, ["-e", "process.stdout.write(require(process.argv[1]).versionLine())", owned.module], {
      encoding: "utf8",
    });
    assert.equal(line, `@weave-os/router ${packageVersion} (${owned.commit} ${owned.builtAt})`);
  } finally {
    fs.rmSync(owned.dir, { recursive: true, force: true });
  }
});

// A copy that git does not own must not borrow a foreign checkout's HEAD, even
// when GIT_DIR/GIT_WORK_TREE point at one.
test("a non-owned copy ignores a foreign GIT_DIR", () => {
  const foreign = fs.mkdtempSync(path.join(os.tmpdir(), "weave-foreign-"));
  const sandbox = fs.mkdtempSync(path.join(os.tmpdir(), "weave-version-"));
  try {
    execFileSync("git", ["init", "-q"], { cwd: foreign });
    fs.writeFileSync(path.join(foreign, "x.txt"), "x");
    execFileSync("git", ["add", "x.txt"], { cwd: foreign });
    execFileSync("git", ["-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init"], { cwd: foreign });
    fs.copyFileSync(path.join(packageDirectory, "package.json"), path.join(sandbox, "package.json"));
    fs.copyFileSync(path.join(packageDirectory, "version.js"), path.join(sandbox, "version.js"));
    const line = execFileSync(process.execPath, ["-e", "process.stdout.write(require(process.argv[1]).versionLine())", path.join(sandbox, "version.js")], {
      encoding: "utf8",
      env: { ...process.env, GIT_DIR: path.join(foreign, ".git"), GIT_WORK_TREE: foreign },
    });
    assert.equal(line, `@weave-os/router ${packageVersion}`);
  } finally {
    fs.rmSync(foreign, { recursive: true, force: true });
    fs.rmSync(sandbox, { recursive: true, force: true });
  }
});

// A copy that git does not own (installed under node_modules/, or unpacked
// outside the source tree) must not reach for a discovered enclosing repo's
// HEAD. With a partial build-info.json present, only its field survives and the
// missing one is dropped, rather than mixing a tarball commit with a foreign
// repo's date.
test("a partial build-info.json is not mixed with a foreign repo", () => {
  const enclosing = fs.mkdtempSync(path.join(os.tmpdir(), "weave-enclosing-"));
  const installed = path.join(enclosing, "node_modules", "@weave-os", "router");
  try {
    execFileSync("git", ["init", "-q"], { cwd: enclosing });
    fs.writeFileSync(path.join(enclosing, "x.txt"), "x");
    execFileSync("git", ["add", "x.txt"], { cwd: enclosing });
    execFileSync("git", ["-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init"], { cwd: enclosing });
    fs.mkdirSync(installed, { recursive: true });
    fs.copyFileSync(path.join(packageDirectory, "package.json"), path.join(installed, "package.json"));
    fs.copyFileSync(path.join(packageDirectory, "version.js"), path.join(installed, "version.js"));
    fs.writeFileSync(path.join(installed, "build-info.json"), JSON.stringify({ commit: "deadbee", builtAt: "" }));
    const line = execFileSync(process.execPath, ["-e", "process.stdout.write(require(process.argv[1]).versionLine())", path.join(installed, "version.js")], {
      encoding: "utf8",
    });
    assert.equal(line, `@weave-os/router ${packageVersion} (deadbee)`);
  } finally {
    fs.rmSync(enclosing, { recursive: true, force: true });
  }
});

// An inherited GIT_CEILING_DIRECTORIES between the module and the repo root must
// not stop discovery: the installer clears it, so an owning checkout still
// reports its HEAD rather than dropping to no stamp.
test("an inherited GIT_CEILING_DIRECTORIES does not drop an owned stamp", () => {
  const owned = ownedCheckout();
  try {
    const line = execFileSync(process.execPath, ["-e", "process.stdout.write(require(process.argv[1]).versionLine())", owned.module], {
      encoding: "utf8",
      // A ceiling at the repo root's parent would hide .git one level up.
      env: { ...process.env, GIT_CEILING_DIRECTORIES: path.dirname(owned.dir) },
    });
    assert.equal(line, `@weave-os/router ${packageVersion} (${owned.commit} ${owned.builtAt})`);
  } finally {
    fs.rmSync(owned.dir, { recursive: true, force: true });
  }
});
