const assert = require("node:assert/strict");
const { execFile } = require("node:child_process");
const { once } = require("node:events");
const fs = require("node:fs/promises");
const http = require("node:http");
const os = require("node:os");
const path = require("node:path");
const { test } = require("node:test");
const { promisify } = require("node:util");

test("run the action against a local router", async (t) => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), "weave-action-"));
  t.after(() => fs.rm(dir, { recursive: true, force: true }));
  const output = path.join(dir, "output");
  const prompt = "Summarize this release:\nFix CSV export";
  const answer = "First line\nEOF\nlast line";
  const requests = [];
  let status = 200;
  let reason = "stop";
  const server = http.createServer(async (req, res) => {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    requests.push([req.method, req.url, req.headers["x-weave-router-key"], JSON.parse(Buffer.concat(chunks))]);
    res.writeHead(status);
    res.end(JSON.stringify({ choices: [{ finish_reason: reason, message: { content: answer } }] }));
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  t.after(() => server.close());
  const env = {
    INPUT_PROMPT: prompt, "INPUT_ROUTER-KEY": "rk_fixture",
    "INPUT_BASE-URL": `http://127.0.0.1:${server.address().port}/v1/`, GITHUB_OUTPUT: output,
  };
  const invoke = () => promisify(execFile)(process.execPath, [path.join(__dirname, "run.cjs")], { env });
  assert.deepEqual(await invoke(), { stdout: "", stderr: "" });
  assert.deepEqual(requests, [["POST", "/v1/chat/completions", "rk_fixture",
    { model: "weave-auto", messages: [{ role: "user", content: prompt }] }]]);
  const saved = await fs.readFile(output, "utf8");
  const delimiter = saved.split("\n")[0].slice("response<<".length);
  assert.ok(delimiter);
  assert.equal(saved, `response<<${delimiter}\n${answer}\n${delimiter}\n`);
  status = 402;
  await assert.rejects(invoke(), { stderr: "Weave Router returned HTTP 402.\n" });
  status = 200;
  reason = "length";
  await assert.rejects(invoke(), { stderr: "Weave Router did not return a complete text response.\n" });
  env["INPUT_ROUTER-KEY"] = "";
  await assert.rejects(invoke(), { stderr: "Set both router-key and prompt.\n" });
  assert.equal(requests.length, 3);
  assert.equal(await fs.readFile(output, "utf8"), saved);
});
