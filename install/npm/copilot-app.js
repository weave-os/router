const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { emitKeypressEvents } = require("node:readline");

const providerId = "weave-router";
const modelRowId = "weave-router-auto";
const providerName = "Weave Router";
const hostedBaseUrl = "https://router.weaveos.com";
const quitApp = "Quit the GitHub Copilot app (including from the system tray or menu bar) and retry.";
const identityHeaders = ["X-Weave-User-Email", "X-Weave-User-Name"];
const usage = "Usage: npx @weave-os/router --copilot --app [--base-url URL | --local] [--uninstall]";

async function setupCopilotApp(args) {
  if (!args.includes("--copilot")) throw new Error(usage);
  if (args.includes("--help") || args.includes("-h")) {
    console.log(usage);
    return;
  }
  let baseUrl;
  let uninstall = false;
  for (let index = 0; index < args.length; index++) {
    switch (args[index]) {
      case "--copilot":
      case "--app":
        break;
      case "--base-url": {
        const value = args[++index];
        if (!value || value.startsWith("--")) throw new Error("--base-url requires a value.");
        baseUrl = value;
        break;
      }
      case "--local":
        baseUrl = "http://localhost:8080";
        break;
      case "--uninstall":
        uninstall = true;
        break;
      default:
        throw new Error(`Unsupported Copilot app setup argument. ${usage}`);
    }
  }

  const copilotHome = process.env.COPILOT_HOME || path.join(os.homedir(), ".copilot");
  const database = path.join(copilotHome, "data.db");
  if (!fs.existsSync(database)) {
    throw new Error(`${database} not found. Open the GitHub Copilot app once and sign in, quit it, then retry.`);
  }

  if (uninstall) {
    runSql(database, [
      `DELETE FROM provider_models WHERE id = ${quote(modelRowId)};`,
      `DELETE FROM model_providers WHERE id = ${quote(providerId)}
         AND NOT EXISTS (SELECT 1 FROM provider_models WHERE provider_id = ${quote(providerId)});`,
    ]);
    if (savedAppProvider(database)) {
      console.log("Removed the Weave Router model. The Weave Router provider and its saved key were kept because other models use it; delete those models in the app to remove it.");
    } else {
      console.log("Removed Weave Router from the GitHub Copilot app. Other providers were left unchanged.");
    }
    return;
  }

  // Saved keys are reused only for the Router they were saved for, so a key
  // never reaches a different server.
  const saved = [savedAppProvider(database), savedCliProvider(copilotHome)].filter(Boolean);
  const explicitUrl = baseUrl ?? process.env.WEAVE_ROUTER_URL;
  const root = explicitUrl ? apiRoot(explicitUrl) : (saved[0]?.root ?? hostedBaseUrl);
  const savedProvider = saved.find((provider) => provider.root === root && savedKey(provider));
  const reusableKey = savedProvider ? savedKey(savedProvider) : "";
  const key = process.env.WEAVE_ROUTER_KEY || reusableKey || await promptKey();
  if (!key || /[\s"\\]/.test(key)) throw new Error("Set WEAVE_ROUTER_KEY to your Router key and retry.");
  // Identity headers belong to the saved key's owner, so they travel only with that key.
  const identity = reusableKey === key ? savedProvider.headers : {};
  const headers = Object.fromEntries(identityHeaders
    .filter((name) => typeof identity[name] === "string" && identity[name])
    .map((name) => [name, identity[name]]));
  headers["X-App"] = "copilot";
  headers["X-Weave-Router-Key"] = key;
  // The key travels in a header with authKind "none" so the app never stores it
  // in the OS keychain or forwards it as an Anthropic credential.
  const settings = JSON.stringify({
    baseUrl: root,
    wireApi: "completions",
    authKind: "none",
    headersJson: JSON.stringify(headers),
  });
  runSql(database, [
    `INSERT INTO model_providers (id, name, type, settings_json) VALUES (${quote(providerId)}, ${quote(providerName)}, 'anthropic', ${quote(settings)})
       ON CONFLICT(id) DO UPDATE SET name = excluded.name, type = excluded.type, settings_json = excluded.settings_json,
         updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now');`,
    `INSERT INTO provider_models (id, provider_id, model_id, display_name, max_prompt_tokens, max_output_tokens)
       VALUES (${quote(modelRowId)}, ${quote(providerId)}, 'auto', ${quote(providerName)}, 468000, 32000)
       ON CONFLICT(provider_id, model_id) DO UPDATE SET display_name = excluded.display_name,
         max_prompt_tokens = excluded.max_prompt_tokens, max_output_tokens = excluded.max_output_tokens,
         updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now');`,
  ]);
  console.log(`Weave Router is configured for the GitHub Copilot app at ${root}.`);
  console.log(`The Router key is stored in ${database}. To rotate it, rerun this command with WEAVE_ROUTER_KEY set to the new key.`);
  console.log("Open the app and pick Weave Router under Other providers in the model picker.");
}

function apiRoot(baseUrl) {
  const url = routerUrl(baseUrl);
  url.pathname = url.pathname.replace(/\/+$/, "").replace(/\/v1(\/messages)?$/, "");
  return url.href.replace(/\/+$/, "");
}

function routerUrl(baseUrl) {
  let url;
  try {
    url = new URL(baseUrl);
  } catch {
    throw new Error("Pass a valid Router URL with --base-url.");
  }
  const loopback = ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname);
  if ((url.protocol !== "https:" && !(url.protocol === "http:" && loopback))
      || url.username || url.password || url.search || url.hash) {
    throw new Error("Use an HTTPS Router URL or a loopback HTTP URL, without credentials, query parameters, or a fragment.");
  }
  return url;
}

// Saved URLs are already normalized, so only the CLI's OpenAI "/v1" suffix is removed.
function savedRoot(baseUrl, versionSuffix = "") {
  const url = routerUrl(baseUrl);
  url.pathname = url.pathname.replace(/\/+$/, "");
  if (versionSuffix && url.pathname.endsWith(versionSuffix)) url.pathname = url.pathname.slice(0, -versionSuffix.length);
  return url.href.replace(/\/+$/, "");
}

function savedKey(provider) {
  const key = provider.headers?.["X-Weave-Router-Key"];
  return typeof key === "string" ? key : "";
}

function savedCliProvider(copilotHome) {
  try {
    const config = JSON.parse(fs.readFileSync(path.join(copilotHome, "providers.json"), "utf8"));
    const provider = config.providers?.find((entry) => entry?.name === "weave");
    return provider ? { root: savedRoot(provider.baseUrl, provider.type === "openai" ? "/v1" : ""), headers: provider.headers ?? {} } : undefined;
  } catch {
    return undefined;
  }
}

function savedAppProvider(database) {
  try {
    const settings = JSON.parse(querySettings(database));
    return { root: savedRoot(settings.baseUrl), headers: JSON.parse(settings.headersJson || "{}") };
  } catch {
    return undefined;
  }
}

function querySettings(database) {
  const query = `SELECT settings_json FROM model_providers WHERE id = ${quote(providerId)};`;
  const sqlite = loadSqlite();
  if (sqlite) {
    const db = new sqlite.DatabaseSync(database, { readOnly: true });
    try {
      return db.prepare(query).get()?.settings_json ?? "";
    } finally {
      db.close();
    }
  }
  const sqlite3Query = spawnSync("sqlite3", ["-readonly", "-noheader", "-list", database, query], { encoding: "utf8" });
  return sqlite3Query.status === 0 ? sqlite3Query.stdout.trim() : "";
}

function quote(value) {
  return `'${String(value).replace(/'/g, "''")}'`;
}

// The app keeps data.db open while it runs, including from the tray, and can
// overwrite this change on exit. SQLite locks the file only during a
// transaction, so an idle app is detected by its open handle.
function runSql(database, statements) {
  if (databaseOpenElsewhere(database)) throw new Error(quitApp);
  restrictToOwner(database);
  const script = ["PRAGMA foreign_keys = ON;", "PRAGMA locking_mode = EXCLUSIVE;", "BEGIN EXCLUSIVE;", ...statements, "COMMIT;"].join("\n");
  let error;
  const sqlite = loadSqlite();
  if (sqlite) {
    const db = new sqlite.DatabaseSync(database, { timeout: 0 });
    try {
      db.exec(script);
    } catch (caught) {
      error = caught.message;
    } finally {
      db.close();
    }
  } else {
    const sqlite3Run = spawnSync("sqlite3", ["-bail", database], { input: script, encoding: "utf8" });
    if (sqlite3Run.error?.code === "ENOENT") throw new Error("Use Node.js 22.13 or newer, or install the sqlite3 command, and retry.");
    if (sqlite3Run.status !== 0) error = (sqlite3Run.stderr || sqlite3Run.error?.message || "sqlite3 failed").trim();
  }
  if (!error) return;
  if (/locked|busy/i.test(error)) throw new Error(quitApp);
  if (/no such (table|column)/i.test(error)) throw new Error("This GitHub Copilot app version stores providers differently. Update the app and retry.");
  throw new Error(`Couldn't update ${database}: ${error}`);
}

// The provider row holds the Router key, so only the owner may read the database. SQLite gives new -wal and -shm files the database's mode.
function restrictToOwner(database) {
  if (process.platform === "win32") return;
  for (const file of [database, `${database}-wal`, `${database}-shm`]) {
    if (fs.existsSync(file)) fs.chmodSync(file, 0o600);
  }
}

function loadSqlite() {
  const emit = process.emitWarning;
  process.emitWarning = () => {};
  try {
    return require("node:sqlite");
  } catch {
    return null;
  } finally {
    process.emitWarning = emit;
  }
}

function databaseOpenElsewhere(database) {
  if (process.platform === "win32") {
    try {
      fs.closeSync(fs.openSync(database, fs.constants.O_RDWR | fs.constants.UV_FS_O_EXLOCK));
      return false;
    } catch {
      return true;
    }
  }
  if (process.platform === "linux") {
    const databasePath = fs.realpathSync(database);
    return fs.readdirSync("/proc").some((pid) => {
      if (!/^\d+$/.test(pid) || Number(pid) === process.pid) return false;
      try {
        return fs.readdirSync(`/proc/${pid}/fd`).some((fd) => {
          try {
            return fs.readlinkSync(`/proc/${pid}/fd/${fd}`) === databasePath;
          } catch {
            return false;
          }
        });
      } catch {
        return false;
      }
    });
  }
  const lsof = spawnSync("lsof", ["-t", "--", database], { stdio: "ignore" });
  if (lsof.status === 0) return true;
  if (lsof.status === 1) return false;
  throw new Error(`Couldn't check whether the GitHub Copilot app is running (lsof is unavailable). ${quitApp}`);
}

async function promptKey() {
  if (!process.stdin.isTTY || typeof process.stdin.setRawMode !== "function") return "";
  process.stdout.write("Router key (input hidden; get one at https://app.weaveos.com/start): ");
  emitKeypressEvents(process.stdin);
  process.stdin.setRawMode(true);
  process.stdin.resume();
  return new Promise((resolve, reject) => {
    let key = "";
    const finish = (settle) => {
      process.stdin.removeListener("keypress", onKeypress);
      process.stdin.setRawMode(false);
      process.stdin.pause();
      process.stdout.write("\n");
      settle();
    };
    const onKeypress = (character, event = {}) => {
      if (event.ctrl && event.name === "c") finish(() => reject(new Error("Cancelled.")));
      else if (event.name === "return" || event.name === "enter") finish(() => resolve(key.trim()));
      else if (event.name === "backspace") key = key.slice(0, -1);
      else if (character && !event.ctrl && !event.meta) key += character;
    };
    process.stdin.on("keypress", onKeypress);
  });
}

if (require.main === module) {
  setupCopilotApp(process.argv.slice(2)).catch((error) => {
    console.error("Weave Router:", error.message);
    process.exit(1);
  });
}

module.exports = { setupCopilotApp };
