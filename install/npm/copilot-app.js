const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

const providerId = "weave-router";
const modelRowId = "weave-router-auto";
const providerName = "Weave Router";
const hostedBaseUrl = "https://router.weaveos.com";
const usage = "Usage: npx @weave-os/router --copilot --app [--base-url URL | --local] [--uninstall]";

function setupCopilotApp(args) {
  if (!args.includes("--copilot")) throw new Error(usage);
  if (args.includes("--help") || args.includes("-h")) {
    console.log(usage);
    return;
  }
  let baseUrl;
  let uninstall = false;
  for (let index = 0; index < args.length; index++) {
    const option = args[index];
    switch (option) {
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
      `DELETE FROM provider_models WHERE provider_id = ${quote(providerId)};`,
      `DELETE FROM model_providers WHERE id = ${quote(providerId)};`,
    ]);
    console.log("Removed Weave Router from the GitHub Copilot app. Other providers were left unchanged.");
    return;
  }

  const root = apiRoot(baseUrl ?? (process.env.WEAVE_ROUTER_URL || hostedBaseUrl));
  const headers = { ...cliIdentity(copilotHome), "X-App": "copilot" };
  const key = process.env.WEAVE_ROUTER_KEY || headers["X-Weave-Router-Key"] || promptKey();
  if (!key || /[\s"\\]/.test(key)) throw new Error("Set WEAVE_ROUTER_KEY to your Router key and retry.");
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
  console.log(`The Router key is stored in ${database}. Rerun this command to rotate it.`);
  console.log("Open the app and pick Weave Router under Other providers in the model picker.");
}

function apiRoot(baseUrl) {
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
  url.pathname = url.pathname.replace(/\/+$/, "").replace(/\/v1(\/messages)?$/, "");
  return url.href.replace(/\/+$/, "");
}

// Reuses the key and identity headers from a Copilot CLI install, if present.
function cliIdentity(copilotHome) {
  try {
    const config = JSON.parse(fs.readFileSync(path.join(copilotHome, "providers.json"), "utf8"));
    const headers = config.providers?.find((provider) => provider?.name === "weave")?.headers ?? {};
    return Object.fromEntries(["X-Weave-Router-Key", "X-Weave-User-Email", "X-Weave-User-Name"]
      .filter((name) => typeof headers[name] === "string" && headers[name])
      .map((name) => [name, headers[name]]));
  } catch {
    return {};
  }
}

function quote(value) {
  return `'${String(value).replace(/'/g, "''")}'`;
}

// The app keeps data.db open while it runs, including from the tray, so a failed
// exclusive lock means it is open and could overwrite this change.
function runSql(database, statements) {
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
    const result = spawnSync("sqlite3", ["-bail", database], { input: script, encoding: "utf8" });
    if (result.error?.code === "ENOENT") throw new Error("Use Node.js 22.13 or newer, or install the sqlite3 command, and retry.");
    if (result.status !== 0) error = (result.stderr || result.error?.message || "sqlite3 failed").trim();
  }
  if (!error) return;
  if (/locked|busy/i.test(error)) throw new Error("Quit the GitHub Copilot app (including from the system tray or menu bar) and retry.");
  if (/no such (table|column)/i.test(error)) throw new Error("This GitHub Copilot app version stores providers differently. Update the app and retry.");
  throw new Error(`Couldn't update ${database}: ${error}`);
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

function promptKey() {
  let fd;
  try {
    fd = fs.openSync(process.platform === "win32" ? "CONIN$" : "/dev/tty", "r");
  } catch {
    return "";
  }
  try {
    process.stdout.write("Router key (input hidden; get one at https://app.weaveos.com/start): ");
    const hide = process.platform !== "win32" && spawnSync("stty", ["-echo"], { stdio: [fd, "ignore", "ignore"] }).status === 0;
    const buffer = Buffer.alloc(1024);
    let key = "";
    while (!key.includes("\n")) {
      const read = fs.readSync(fd, buffer, 0, buffer.length, null);
      if (read <= 0) break;
      key += buffer.toString("utf8", 0, read);
    }
    if (hide) spawnSync("stty", ["echo"], { stdio: [fd, "ignore", "ignore"] });
    process.stdout.write("\n");
    return key.trim();
  } finally {
    fs.closeSync(fd);
  }
}

module.exports = { setupCopilotApp };
