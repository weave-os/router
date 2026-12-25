const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { createInterface } = require("node:readline");
const { pathToFileURL } = require("node:url");

const usage = "Usage: weave-router rewind [transcript.jsonl | --demo] [--out report.html]\n" +
  "Read one Claude Code transcript locally. With no transcript, show a synthetic demo.";

function catalog() {
  const bundled = path.join(__dirname, "prices.generated.json");
  const prices = require(fs.existsSync(bundled) ? bundled : "../../bench/weave_bench/prices.generated.json");
  // A source checkout may still have a prepack file from before aliases were bundled.
  const aliases = prices.aliases ?? require("../../export/model_catalog.json").aliases;
  return { ...prices, aliases };
}

// Only known catalog IDs and numeric counters may reach the report.
function price(message, { models, aliases }) {
  if (typeof message.model !== "string") return null;
  let model = message.model;
  // Scan once from the end so repeated opening brackets cannot trigger backtracking.
  if (model.endsWith("]")) {
    const start = model.lastIndexOf("[");
    if (start < 0 || model.indexOf("]", start) !== model.length - 1) return null;
    model = model.slice(0, start);
  }
  model = model.replace(/-\d{8}$/, "");
  if (Object.hasOwn(aliases, model)) model = aliases[model];
  if (!Object.hasOwn(models, model)) return null;
  const rates = models[model];
  const { input_tokens: input, output_tokens: output, cache_creation_input_tokens: write = 0,
    cache_read_input_tokens: read = 0 } = message.usage ?? {};
  if (![input, output, write, read].every(n => Number.isSafeInteger(n) && n >= 0)) return null;
  const inputRate = rates.input_usd_per_million / 1e6;
  const weighted = input + write * rates.cache_write_multiplier + read * rates.cache_read_multiplier;
  const cost = weighted * inputRate + output * rates.output_usd_per_million / 1e6;
  // The slider can only reprice uncached input. Writes and output stay fixed.
  const maxSavings = input * inputRate * Math.max(0, 1 - rates.cache_read_multiplier);
  return { model, input, output, write, read, cost, maxSavings };
}

async function transcript(file, prices) {
  if (!fs.statSync(file).isFile()) throw new Error("Expected a regular JSONL file.");
  const lines = createInterface({ input: fs.createReadStream(file), crlfDelay: Infinity });
  const requests = new Map();
  let skipped = 0;
  for await (const line of lines) {
    if (!line.trim()) continue;
    let entry;
    try {
      entry = JSON.parse(line);
    } catch {
      skipped++;
      continue;
    }
    if (entry?.type !== "assistant") continue;
    const m = entry.message;
    if (m?.model === "<synthetic>" || m?.model === "weave-router") continue;
    // Keep the first position and the last usage block for a repeated message.
    const key = typeof m?.id === "string" && m.id ? m.id : Symbol();
    if (m?.usage) requests.set(key, price(m, prices));
    else if (!requests.has(key)) requests.set(key, null);
  }
  const rows = [];
  for (const row of requests.values()) {
    if (row) rows.push(row);
    else skipped++;
  }
  if (!rows.length) throw new Error("No priced Claude Code requests found in this transcript.");
  return { rows, skipped };
}

function example(prices) {
  const sample = [
    [12, 0, 430], [16, 75, 375], [22, 80, 520], [28, 82, 610],
    [37, 85, 430], [44, 88, 920], [57, 90, 420], [66, 92, 700],
    [76, 93, 980], [91, 94, 680], [110, 4, 1850], [115, 94, 870],
    [120, 95, 460], [125, 96, 910], [131, 97, 630], [138, 96, 875],
  ];
  const rows = sample.map(([thousands, percent, output]) => price({
    model: "claude-sonnet-4-5",
    usage: { input_tokens: thousands * (100 - percent) * 10,
      cache_read_input_tokens: thousands * percent * 10, output_tokens: output },
  }, prices));
  return { rows, skipped: 0 };
}

async function run(args) {
  if (args.length === 1 && ["--help", "-h"].includes(args[0])) return console.log(usage);
  let out;
  const index = args.indexOf("--out");
  if (index >= 0) {
    out = args[index + 1];
    if (!out || out.startsWith("-")) throw new Error(usage);
    args.splice(index, 2);
  }
  const demo = args.length === 0 || args[0] === "--demo";
  if (args.length > 1 || (!demo && args[0].startsWith("-"))) throw new Error(usage);
  const prices = catalog();
  const { rows, skipped } = demo ? example(prices) : await transcript(args[0], prices);
  const peak = rows.reduce((best, row, i) => row.cost > rows[best].cost ? i : best, 0);
  const total = rows.reduce((sum, row) => sum + row.cost, 0);
  const data = JSON.stringify({ demo, version: prices.pricing_version, rows, skipped, peak, total }).replace(/</g, "\\u003c");
  const template = fs.readFileSync(path.join(__dirname, "rewind.html"), "utf8");
  const html = template.replace("<!--SESSION-->", () => data);
  if (!out) out = path.join(fs.mkdtempSync(path.join(os.tmpdir(), "weave-rewind-")), "report.html");
  fs.writeFileSync(out, html, { flag: "wx", mode: 0o600 });
  if (demo) console.log("Synthetic demo. Pass a Claude Code transcript.jsonl to replay your session.");
  const count = rows.length === 1 ? "1 priced request" : rows.length + " priced requests";
  console.log(count + ", $" + total.toFixed(4) + " estimated" +
    (skipped ? " (partial, " + skipped + " skipped)" : ""));
  console.log("Request " + (peak + 1) + " had the highest estimate at $" + rows[peak].cost.toFixed(4));
  console.log("Open " + pathToFileURL(out).href);
}

run(process.argv.slice(2)).catch((error) => {
  console.error("Weave Rewind:", error.message);
  process.exitCode = 1;
});
