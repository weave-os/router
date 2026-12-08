const assert = require("node:assert/strict");
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const nodeTest = require("node:test");

const sqlite = (() => {
  try {
    return require("node:sqlite");
  } catch {
    return null;
  }
})();
const DatabaseSync = sqlite?.DatabaseSync;
const test = (name, options, fn) => fn
  ? nodeTest.test(name, { ...options, skip: (!sqlite && "node:sqlite unavailable") || options.skip }, fn)
  : nodeTest.test(name, { skip: !sqlite && "node:sqlite unavailable" }, options);

const entrypoint = path.join(__dirname, "bin.js");

// Mirrors the provider tables of the GitHub Copilot app's data.db.
const schema = `
CREATE TABLE accounts (id TEXT PRIMARY KEY NOT NULL);
CREATE TABLE model_providers (
  id TEXT PRIMARY KEY NOT NULL,
  name TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  type TEXT NOT NULL DEFAULT 'openai',
  settings_json TEXT NOT NULL DEFAULT '{}',
  account_id TEXT REFERENCES accounts(id) ON DELETE CASCADE
);
CREATE TABLE provider_models (
  id TEXT PRIMARY KEY NOT NULL,
  provider_id TEXT NOT NULL REFERENCES model_providers(id) ON DELETE CASCADE,
  model_id TEXT NOT NULL,
  wire_model TEXT,
  display_name TEXT NOT NULL,
  max_prompt_tokens INTEGER,
  max_output_tokens INTEGER,
  wire_api_override TEXT CHECK (wire_api_override IS NULL OR wire_api_override IN ('completions', 'responses')),
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
  supported_reasoning_efforts TEXT,
  supports_vision INTEGER NOT NULL DEFAULT 0 CHECK (supports_vision IN (0, 1)),
  UNIQUE (provider_id, model_id)
);
PRAGMA journal_mode = WAL;
INSERT INTO model_providers (id, name, type, settings_json) VALUES
  ('other', 'Local', 'ollama', '{"baseUrl":"http://localhost:11434","wireApi":"completions","authKind":"none","headersJson":"{}"}');
INSERT INTO provider_models (id, provider_id, model_id, display_name) VALUES ('other-model', 'other', 'llama', 'Llama');
`;

function fixture(t, { createDatabase = true } = {}) {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), "weave-copilot-app-"));
  t.after(() => fs.rmSync(home, { recursive: true, force: true }));
  const copilotHome = path.join(home, ".copilot");
  const database = path.join(copilotHome, "data.db");
  fs.mkdirSync(copilotHome);
  if (createDatabase) {
    const db = new DatabaseSync(database);
    db.exec(schema);
    db.close();
  }
  const run = (args, { key = "rk_fixture_key", nodeFlags = [], url = "" } = {}) => spawnSync(process.execPath, [...nodeFlags, entrypoint, "--copilot", "--app", ...args], {
    encoding: "utf8",
    input: "",
    env: { ...process.env, HOME: home, USERPROFILE: home, COPILOT_HOME: copilotHome, WEAVE_ROUTER_KEY: key, WEAVE_ROUTER_URL: url },
  });
  const rows = () => {
    const db = new DatabaseSync(database, { readOnly: true });
    try {
      return {
        providers: db.prepare("SELECT id, name, type, settings_json, account_id FROM model_providers ORDER BY id").all().map((row) => ({ ...row })),
        models: db.prepare("SELECT id, provider_id, model_id, display_name, max_prompt_tokens, max_output_tokens FROM provider_models ORDER BY id").all().map((row) => ({ ...row })),
      };
    } finally {
      db.close();
    }
  };
  const weave = () => {
    const provider = rows().providers.find((row) => row.id === "weave-router");
    if (!provider) return undefined;
    const settings = JSON.parse(provider.settings_json);
    return { ...provider, settings, headers: JSON.parse(settings.headersJson) };
  };
  return { home, copilotHome, database, run, rows, weave };
}

test("adds a header-authenticated Anthropic provider and keeps other providers", (t) => {
  const { database, run, rows, weave } = fixture(t);
  fs.chmodSync(database, 0o644);
  const command = run([]);
  assert.equal(command.status, 0, command.stderr);
  assert.doesNotMatch(command.stdout + command.stderr, /rk_fixture_key/);
  if (process.platform !== "win32") assert.equal(fs.statSync(database).mode & 0o777, 0o600);
  const provider = weave();
  assert.equal(provider.name, "Weave Router");
  assert.equal(provider.type, "anthropic");
  assert.equal(provider.account_id, null);
  assert.deepEqual({ ...provider.settings, headersJson: undefined }, {
    baseUrl: "https://router.weaveos.com",
    wireApi: "completions",
    authKind: "none",
    headersJson: undefined,
  });
  assert.deepEqual(provider.headers, { "X-App": "copilot", "X-Weave-Router-Key": "rk_fixture_key" });
  assert.deepEqual(rows().models, [
    { id: "other-model", provider_id: "other", model_id: "llama", display_name: "Llama", max_prompt_tokens: null, max_output_tokens: null },
    { id: "weave-router-auto", provider_id: "weave-router", model_id: "auto", display_name: "Weave Router", max_prompt_tokens: 468000, max_output_tokens: 32000 },
  ]);
  assert.deepEqual(rows().providers.map((row) => row.id), ["other", "weave-router"]);
});

test("rerunning updates the URL and key in place", (t) => {
  const { run, rows, weave } = fixture(t);
  assert.equal(run([]).status, 0);
  const rerun = run(["--base-url", "https://example.test/router/v1/messages/"], { key: "rk_rotated" });
  assert.equal(rerun.status, 0, rerun.stderr);
  assert.equal(weave().settings.baseUrl, "https://example.test/router");
  assert.equal(weave().headers["X-Weave-Router-Key"], "rk_rotated");
  assert.equal(rows().providers.length, 2);
  assert.equal(rows().models.length, 2);

  const rotate = run([], { key: "rk_rotated_again" });
  assert.equal(rotate.status, 0, rotate.stderr);
  assert.equal(weave().settings.baseUrl, "https://example.test/router");
  assert.equal(weave().headers["X-Weave-Router-Key"], "rk_rotated_again");

  const reuse = run([], { key: "" });
  assert.equal(reuse.status, 0, reuse.stderr);
  assert.equal(weave().headers["X-Weave-Router-Key"], "rk_rotated_again");

  const local = run(["--local"], { key: "" });
  assert.notEqual(local.status, 0);
  assert.match(local.stderr, /WEAVE_ROUTER_KEY/);
  assert.equal(weave().settings.baseUrl, "https://example.test/router");
});

test("reuses the Copilot CLI key and identity only for the CLI's Router", (t) => {
  const { copilotHome, run, weave } = fixture(t);
  fs.writeFileSync(path.join(copilotHome, "providers.json"), JSON.stringify({
    providers: [{
      name: "weave",
      type: "openai",
      baseUrl: "https://cli-router.example.test/v1",
      headers: { "X-Weave-Router-Key": "rk_cli", "X-Weave-User-Email": "dev@example.test", "X-Custom": "dropped" },
    }],
  }));
  const elsewhere = run([], { key: "", url: "https://env-router.example.test" });
  assert.notEqual(elsewhere.status, 0);
  assert.match(elsewhere.stderr, /WEAVE_ROUTER_KEY/);
  assert.equal(weave(), undefined);

  const command = run([], { key: "" });
  assert.equal(command.status, 0, command.stderr);
  assert.equal(weave().settings.baseUrl, "https://cli-router.example.test");
  assert.deepEqual(weave().headers, { "X-Weave-Router-Key": "rk_cli", "X-Weave-User-Email": "dev@example.test", "X-App": "copilot" });
});

test("refuses to write while the app holds the database", (t) => {
  const { database, run, weave } = fixture(t);
  const holder = spawnSync(process.execPath, ["-e", `
    const { DatabaseSync } = require("node:sqlite");
    const { spawnSync } = require("node:child_process");
    const db = new DatabaseSync(${JSON.stringify(database)});
    db.exec("BEGIN EXCLUSIVE");
    const copilotRun = spawnSync(process.execPath, process.argv.slice(1), { encoding: "utf8", env: process.env });
    db.exec("ROLLBACK");
    process.stdout.write(JSON.stringify(copilotRun));
  `, entrypoint, "--copilot", "--app"], { encoding: "utf8", env: { ...process.env, COPILOT_HOME: path.dirname(database), WEAVE_ROUTER_KEY: "rk_fixture_key" } });
  const copilotRun = JSON.parse(holder.stdout);
  assert.notEqual(copilotRun.status, 0);
  assert.match(copilotRun.stderr, /Quit the GitHub Copilot app/);
  assert.equal(weave(), undefined);
  assert.equal(run([]).status, 0);
});

test("refuses to write while the app has the database open but idle", (t) => {
  const { database, run, weave } = fixture(t);
  const holder = spawnSync(process.execPath, ["-e", `
    const { DatabaseSync } = require("node:sqlite");
    const { spawnSync } = require("node:child_process");
    const db = new DatabaseSync(${JSON.stringify(database)});
    db.prepare("SELECT 1 FROM model_providers").all();
    const copilotRun = spawnSync(process.execPath, process.argv.slice(1), { encoding: "utf8", env: process.env });
    db.close();
    process.stdout.write(JSON.stringify(copilotRun));
  `, entrypoint, "--copilot", "--app"], { encoding: "utf8", env: { ...process.env, COPILOT_HOME: path.dirname(database), WEAVE_ROUTER_KEY: "rk_fixture_key" } });
  const copilotRun = JSON.parse(holder.stdout);
  assert.notEqual(copilotRun.status, 0);
  assert.match(copilotRun.stderr, /Quit the GitHub Copilot app/);
  assert.equal(weave(), undefined);
  assert.equal(run([]).status, 0);
});

test("uninstall removes only the Weave Router rows", (t) => {
  const { database, run, rows } = fixture(t);
  assert.equal(run([]).status, 0);
  const command = run(["--uninstall"], { key: "" });
  assert.equal(command.status, 0, command.stderr);
  assert.deepEqual(rows().providers.map((row) => row.id), ["other"]);
  assert.deepEqual(rows().models.map((row) => row.id), ["other-model"]);

  assert.equal(run([]).status, 0);
  const db = new DatabaseSync(database);
  db.exec("INSERT INTO provider_models (id, provider_id, model_id, display_name) VALUES ('user-model', 'weave-router', 'claude-opus', 'Opus')");
  db.close();
  const kept = run(["--uninstall"], { key: "" });
  assert.equal(kept.status, 0, kept.stderr);
  assert.match(kept.stdout, /provider and its saved key were kept/);
  assert.deepEqual(rows().providers.map((row) => row.id), ["other", "weave-router"]);
  assert.deepEqual(rows().models.map((row) => row.id), ["other-model", "user-model"]);
});

test("keeps saved mount paths and sends CLI identity only with the CLI key", (t) => {
  const { copilotHome, run, weave } = fixture(t);
  fs.writeFileSync(path.join(copilotHome, "providers.json"), JSON.stringify({
    providers: [{
      name: "weave",
      type: "anthropic",
      baseUrl: "https://example.test/v1",
      headers: { "X-Weave-Router-Key": "rk_cli", "X-Weave-User-Email": "dev@example.test" },
    }],
  }));
  const reuse = run([], { key: "" });
  assert.equal(reuse.status, 0, reuse.stderr);
  assert.equal(weave().settings.baseUrl, "https://example.test/v1");
  assert.equal(weave().headers["X-Weave-User-Email"], "dev@example.test");

  const otherKey = run([], { key: "rk_app" });
  assert.equal(otherKey.status, 0, otherKey.stderr);
  assert.equal(weave().settings.baseUrl, "https://example.test/v1");
  assert.deepEqual(weave().headers, { "X-App": "copilot", "X-Weave-Router-Key": "rk_app" });

  const rerun = run([], { key: "" });
  assert.equal(rerun.status, 0, rerun.stderr);
  assert.deepEqual(weave().headers, { "X-App": "copilot", "X-Weave-Router-Key": "rk_app" });
});

test("rejects missing app data, insecure URLs, and mixed targets without writing", (t) => {
  const missing = fixture(t, { createDatabase: false });
  const noDatabase = missing.run([]);
  assert.notEqual(noDatabase.status, 0);
  assert.match(noDatabase.stderr, /Open the GitHub Copilot app once/);

  const { run, weave } = fixture(t);
  const insecure = run(["--base-url", "http://example.test"]);
  assert.notEqual(insecure.status, 0);
  assert.match(insecure.stderr, /HTTPS/);
  const noKey = run([], { key: "" });
  assert.notEqual(noKey.status, 0);
  assert.match(noKey.stderr, /WEAVE_ROUTER_KEY/);
  const mixed = run(["--vscode"]);
  assert.notEqual(mixed.status, 0);
  assert.match(mixed.stderr, /either --app or --vscode/);
  assert.equal(weave(), undefined);
});

const sqliteCli = spawnSync("sqlite3", ["-version"]).status === 0;
test("falls back to the sqlite3 command when node:sqlite is unavailable", { skip: !sqliteCli && "sqlite3 not on PATH" }, (t) => {
  const { run, weave } = fixture(t);
  const command = run([], { nodeFlags: ["--no-experimental-sqlite"] });
  assert.equal(command.status, 0, command.stderr);
  assert.equal(weave().headers["X-Weave-Router-Key"], "rk_fixture_key");
  assert.equal(run(["--uninstall"], { nodeFlags: ["--no-experimental-sqlite"] }).status, 0);
  assert.equal(weave(), undefined);
});
