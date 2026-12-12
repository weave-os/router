const { appendFileSync } = require("node:fs");
const { randomUUID } = require("node:crypto");

async function run() {
  const key = process.env["INPUT_ROUTER-KEY"];
  const prompt = process.env.INPUT_PROMPT;
  if (!key?.trim() || !prompt?.trim()) {
    throw new Error("Set both router-key and prompt.");
  }

  if (/[\r\n]/.test(key)) throw new Error("Invalid router key.");

  const endpoint = new URL(process.env["INPUT_BASE-URL"]);
  const loopback = ["localhost", "127.0.0.1", "[::1]"].includes(endpoint.hostname);
  if (endpoint.protocol !== "https:" && !(loopback && endpoint.protocol === "http:")) {
    throw new Error("Use an HTTPS router URL or a local loopback address.");
  }
  if (endpoint.username || endpoint.password || endpoint.search || endpoint.hash) {
    throw new Error("Use a base URL without credentials, a query, or a fragment.");
  }
  endpoint.pathname = endpoint.pathname.replace(/\/+$/, "") + "/chat/completions";
  const result = await fetch(endpoint, {
    method: "POST",
    redirect: "error",
    signal: AbortSignal.timeout(120_000),
    headers: { "Content-Type": "application/json", "X-Weave-Router-Key": key },
    body: JSON.stringify({ model: "weave-auto", messages: [{ role: "user", content: prompt }] }),
  });
  if (!result.ok) throw new Error(`Weave Router returned HTTP ${result.status}.`);
  const choice = (await result.json()).choices?.[0];
  if (choice?.finish_reason !== "stop" || typeof choice.message?.content !== "string" || !choice.message.content.trim()) {
    throw new Error("Weave Router did not return a complete text response.");
  }

  const delimiter = randomUUID();
  appendFileSync(process.env.GITHUB_OUTPUT, `response<<${delimiter}\n${choice.message.content}\n${delimiter}\n`);
}

run().catch((error) => {
  // JSON parser diagnostics can contain fragments of the response.
  console.error(error instanceof SyntaxError ? "Invalid router response or configuration." : error.message);
  process.exitCode = 1;
});
