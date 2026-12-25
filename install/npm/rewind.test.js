const assert = require("node:assert/strict");
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { test } = require("node:test");

function fixture(t) {
  const cwd = fs.mkdtempSync(path.join(os.tmpdir(), "weave-rewind-"));
  t.after(() => fs.rmSync(cwd, { recursive: true, force: true }));
  const output = path.join(cwd, "report.html");
  const run = (...args) => spawnSync(process.execPath, [path.join(__dirname, "bin.js"), "rewind", ...args], {
    cwd, encoding: "utf8", env: { ...process.env, HOME: cwd, USERPROFILE: cwd },
  });
  function report(lines) {
    fs.writeFileSync(path.join(cwd, "session.jsonl"), lines.join("\r\n"));
    const result = run("session.jsonl", "--out", output);
    assert.equal(result.status, 0, result.stderr);
    const html = fs.readFileSync(output, "utf8");
    const data = JSON.parse(html.match(/<script id="session" type="application\/json">(.+?)<\/script>/)[1]);
    return { html, data, result };
  }
  return { run, report, output };
}

function assistant(id, usage, model = "claude-sonnet-4-5") {
  return JSON.stringify({ type: "assistant", sessionId: "private-session", message: {
    id, model, usage, content: [{ type: "text", text: "</script><script>private-answer</script>" }],
  } });
}

test("prices final usage once per message, retaining request order and separate cache rates", (t) => {
  const { report, output } = fixture(t);
  const usage = { input_tokens: 1000, output_tokens: 200, cache_creation_input_tokens: 400, cache_read_input_tokens: 500 };
  const { data, html, result } = report([
    JSON.stringify({ type: "user", message: { content: "private-prompt" } }),
    assistant("private-id", { input_tokens: 1, output_tokens: 1 }),
    assistant("second", { input_tokens: 2000, output_tokens: 0 }, "claude-haiku-4-5"),
    assistant("private-id", usage, "claude-sonnet-4-5-20250929[1m]"),
    assistant("private-id", usage, "claude-sonnet-4-5-20250929[1m]"),
    assistant("command", usage, "weave-router"), assistant("fake", usage, "<synthetic>"),
  ]);
  assert.equal(data.rows.length, 2);
  assert.equal(data.skipped, 0);
  assert.equal(data.peak, 0);
  assert.ok(Math.abs(data.total - 0.00965) < 1e-10);
  const [first, second] = data.rows;
  assert.equal(first.model, "claude-sonnet-4-5");
  assert.ok(Math.abs(first.cost - 0.00765) < 1e-10);
  assert.ok(Math.abs(first.maxSavings - 0.0027) < 1e-10);
  assert.equal(second.cost, 0.002);
  assert.doesNotMatch(html + result.stdout + result.stderr, /private-|session\.jsonl/);
  assert.match(html, /default-src 'none'/);
  if (process.platform !== "win32") assert.equal(fs.statSync(output).mode & 0o077, 0);
});

test("prices dated Opus 4 requests using the catalog alias after stripping the variant", (t) => {
  const { report } = fixture(t);
  const usage = { input_tokens: 1000, output_tokens: 100 };
  const { data } = report([
    assistant("dated", usage, "claude-opus-4-20250514"),
    assistant("variant", usage, "claude-opus-4-20250514[1m]"),
    assistant("canonical", usage, "claude-opus-4-0"),
  ]);
  assert.equal(data.skipped, 0);
  assert.equal(data.rows.length, 3);
  for (const row of data.rows) {
    assert.equal(row.model, "claude-opus-4-0");
    assert.ok(Math.abs(row.cost - 0.0225) < 1e-10);
  }
});

test("rejects nested and long unterminated variant tags without discarding valid requests", (t) => {
  const { report } = fixture(t);
  const usage = { input_tokens: 1, output_tokens: 1 };
  const { data } = report([
    assistant("nested", usage, "claude-sonnet-4-5[[1m]"),
    assistant("unclosed", usage, "claude-sonnet-4-5" + "[".repeat(32768)),
    assistant("valid", usage, "claude-sonnet-4-5[1m]"),
  ]);
  assert.equal(data.skipped, 2);
  assert.equal(data.rows.length, 1);
  assert.equal(data.rows[0].model, "claude-sonnet-4-5");
});

test("skips broken records and unpriced models without leaking input or merging anonymous requests", (t) => {
  const { report } = fixture(t);
  const valid = { input_tokens: 0, output_tokens: 100 };
  const { data, html, result } = report([
    assistant(undefined, valid), assistant(undefined, valid), assistant("a", valid, "__proto__"),
    assistant("b", valid, "</script>private-model"), assistant("c", { input_tokens: -5, output_tokens: 2 }),
    assistant("d", { input_tokens: "3", output_tokens: 200 }), '{"partial":"private-invalid',
  ]);
  assert.equal(data.rows.length, 2);
  assert.equal(data.rows[0].maxSavings, 0);
  assert.equal(data.skipped, 5);
  assert.match(result.stdout, /partial/i);
  assert.doesNotMatch(html + result.stdout + result.stderr, /private-|__proto__/);
});

test("a late usage block fills its original slot and cache-only input cannot be discounted twice", (t) => {
  const { report } = fixture(t);
  const { data } = report([
    assistant("partial"), assistant("missing"),
    assistant("second", { input_tokens: 0, output_tokens: 2000 }),
    assistant("partial", { input_tokens: 0, output_tokens: 0, cache_read_input_tokens: 1000 }),
    assistant("second"),
  ]);
  assert.equal(data.skipped, 1);
  assert.equal(data.peak, 1);
  assert.equal(data.rows[0].read, 1000);
  assert.equal(data.rows[0].maxSavings, 0);
  assert.equal(data.rows[1].output, 2000);
});

test("handles demo, help, bad input and existing files without invoking the installer", (t) => {
  const { run, output } = fixture(t);
  assert.match(run("--help").stdout, /^Usage: weave-router rewind .*transcript\.jsonl/);
  for (const args of [["--app"], ["missing.jsonl"], ["--demo", "--out"], ["--demo", "other"]]) {
    assert.notEqual(run(...args).status, 0);
  }
  fs.writeFileSync(output, "private-input");
  assert.notEqual(run(output, "--out", output + ".html").status, 0);
  assert.ok(!fs.existsSync(output + ".html"));
  assert.notEqual(run("--demo", "--out", output).status, 0);
  assert.equal(fs.readFileSync(output, "utf8"), "private-input");
  const demo = run("--demo", "--out", output + ".html");
  assert.equal(demo.status, 0, demo.stderr);
  assert.match(demo.stdout, /Request 11/);
  assert.match(fs.readFileSync(output + ".html", "utf8"), /"demo":true/);
});
