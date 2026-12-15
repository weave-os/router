import assert from "node:assert/strict";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import test, { type TestContext } from "node:test";
import type { ExtensionAPI, ExtensionContext } from "@mariozechner/pi-coding-agent";
import { DANGEROUS_SUBAGENT_TOOLS, DEFAULT_READONLY_TOOLS, LSP_BROKER_ENV, LSP_BROKER_TOKEN_ENV } from "../src/config.js";
import { registerDispatch, sanitizeSubagentTools, type SubagentEnvProvider } from "../src/dispatch.js";

interface RegisteredTool {
	name: string;
	execute: (
		toolCallId: string,
		params: { tasks: Array<{ prompt: string; tools?: string[]; cwd?: string }>; readOnly?: boolean },
		signal: AbortSignal | undefined,
		onUpdate: unknown,
		ctx: ExtensionContext,
	) => Promise<{
		content: Array<{ type: string; text: string }>;
		details: { results: Array<{ finalText: string; exitCode: number; error?: string }> };
		isError: boolean;
	}>;
}

function withFakePi(t: TestContext, envOverrides: Record<string, string | undefined> = {}) {
	const dir = fs.mkdtempSync(path.join(os.tmpdir(), "weave-pi-dispatch-test-"));
	const scriptPath = path.join(dir, "fake-pi.mjs");
	fs.writeFileSync(
		scriptPath,
		[
			"process.stdout.write(",
			"  JSON.stringify({",
			'    type: "message_end",',
			"    message: {",
			'      role: "assistant",',
			'      content: [{ type: "text", text: JSON.stringify(process.argv.slice(2)) }],',
			"    },",
			'  }) + "\\n",',
			");",
		].join("\n"),
	);

	const previousArgv1 = process.argv[1];
	const previousEnv = new Map<string, string | undefined>();
	const appliedEnv: Record<string, string | undefined> = {
		WEAVE_ROUTER_KEY: "rk_dispatch_test",
		WEAVE_PI_ALLOW_SUBAGENT_TOOLS: undefined,
		...envOverrides,
	};
	for (const [key, value] of Object.entries(appliedEnv)) {
		previousEnv.set(key, process.env[key]);
		if (value === undefined) delete process.env[key];
		else process.env[key] = value;
	}
	process.argv[1] = scriptPath;

	t.after(() => {
		process.argv[1] = previousArgv1;
		for (const [key, value] of previousEnv.entries()) {
			if (value === undefined) delete process.env[key];
			else process.env[key] = value;
		}
		fs.rmSync(dir, { recursive: true, force: true });
	});

	return { dir };
}

function dispatchHarness(lspBroker?: SubagentEnvProvider) {
	let registered: RegisteredTool | undefined;
	const pi = {
		registerTool(tool: RegisteredTool) {
			registered = tool;
		},
	} as unknown as ExtensionAPI;
	registerDispatch(pi, "/tmp/fake-self.ts", lspBroker);
	assert.ok(registered, "dispatch tool should register");
	const tool = registered;
	return {
		async run(params: { tasks: Array<{ prompt: string; tools?: string[]; cwd?: string }>; readOnly?: boolean }, cwd: string) {
			const ctx = { cwd } as unknown as ExtensionContext;
			const response = await tool.execute("call-1", params, undefined, undefined, ctx);
			assert.equal(response.isError, false, response.content[0]?.text);
			return response.details.results.map((r) => {
				assert.equal(r.exitCode, 0, r.error);
				return JSON.parse(r.finalText) as string[];
			});
		},
	};
}

function toolsFlagValue(argv: string[]): string | undefined {
	const idx = argv.indexOf("--tools");
	return idx === -1 ? undefined : argv[idx + 1];
}

test("sanitizeSubagentTools splits comma-delimited entries and strips dangerous tools", () => {
	assert.deepEqual(sanitizeSubagentTools(["read,bash"]), ["read"]);
	assert.deepEqual(sanitizeSubagentTools(["read, bash, edit"]), ["read"]);
	assert.deepEqual(sanitizeSubagentTools(["read,grep", "find,write,ls"]), ["read", "grep", "find", "ls"]);
});

test("sanitizeSubagentTools falls back to DEFAULT_READONLY_TOOLS when all tokens are dangerous or empty", () => {
	const fromDangerous = sanitizeSubagentTools(["bash,write"]);
	assert.deepEqual(fromDangerous, DEFAULT_READONLY_TOOLS);
	assert.notEqual(fromDangerous, DEFAULT_READONLY_TOOLS);
	assert.deepEqual(sanitizeSubagentTools(["", " , ", "  "]), DEFAULT_READONLY_TOOLS);
	assert.deepEqual(sanitizeSubagentTools([]), DEFAULT_READONLY_TOOLS);
});

test("sanitizeSubagentTools trims whitespace, drops empty tokens, and deduplicates exact tool names", () => {
	assert.deepEqual(sanitizeSubagentTools([" read , , grep "]), ["read", "grep"]);
	assert.deepEqual(sanitizeSubagentTools(["read", "grep,read", "find"]), ["read", "grep", "find"]);
	assert.deepEqual(sanitizeSubagentTools(["READ", "read"]), ["READ", "read"]);
});

test("sanitizeSubagentTools strips mixed-case variants of all dangerous subagent tools", () => {
	const mixedCaseVariants = ["Bash", "EDIT", "WrItE", "Patch", "MultiEdit", "Apply_Patch"];
	assert.equal(mixedCaseVariants.length, DANGEROUS_SUBAGENT_TOOLS.size);
	for (const variant of mixedCaseVariants) {
		assert.ok(DANGEROUS_SUBAGENT_TOOLS.has(variant.toLowerCase()), `expected ${variant} in DANGEROUS_SUBAGENT_TOOLS`);
		assert.deepEqual(sanitizeSubagentTools([variant]), DEFAULT_READONLY_TOOLS);
		assert.deepEqual(sanitizeSubagentTools([`read,${variant}`]), ["read"]);
	}
});

test("dispatch strips comma-delimited dangerous tools from child --tools argv by default", async (t) => {
	const { dir } = withFakePi(t);
	const harness = dispatchHarness();
	const argvs = await harness.run(
		{
			tasks: [
				{ prompt: "case-1", tools: ["read,bash"] },
				{ prompt: "case-2", tools: ["read, bash, edit"] },
				{ prompt: "case-3", tools: ["bash,write"] },
				{ prompt: "case-4", tools: [" read , , grep "] },
			],
		},
		dir,
	);
	assert.deepEqual(argvs.map(toolsFlagValue), [
		"read",
		"read",
		DEFAULT_READONLY_TOOLS.join(","),
		"read,grep",
	]);
});

test("dispatch attaches lsp once using exact tool-name matching when broker env is present", async (t) => {
	const { dir } = withFakePi(t);
	const broker: SubagentEnvProvider = {
		async ensure() {
			return { [LSP_BROKER_ENV]: "/tmp/fake-broker.sock", [LSP_BROKER_TOKEN_ENV]: "tok_test" };
		},
	};
	const withBroker = dispatchHarness(broker);
	const brokerArgvs = await withBroker.run(
		{
			tasks: [
				{ prompt: "append-lsp", tools: ["read"] },
				{ prompt: "comma-lsp", tools: ["read,lsp"] },
				{ prompt: "uppercase-lsp", tools: ["read,LSP"] },
				{ prompt: "existing-lsp", tools: ["lsp", "grep"] },
			],
		},
		dir,
	);
	assert.deepEqual(brokerArgvs.map(toolsFlagValue), ["read,lsp", "read,lsp", "read,LSP,lsp", "lsp,grep"]);

	const withoutBroker = dispatchHarness();
	const [noBrokerArgv] = await withoutBroker.run({ tasks: [{ prompt: "no-broker", tools: ["read"] }] }, dir);
	assert.equal(toolsFlagValue(noBrokerArgv!), "read");
});

test("dispatch preserves opt-in dangerous tools when WEAVE_PI_ALLOW_SUBAGENT_TOOLS=1", async (t) => {
	const { dir } = withFakePi(t, { WEAVE_PI_ALLOW_SUBAGENT_TOOLS: "1" });
	const harness = dispatchHarness();
	const [explicitToolsArgv] = await harness.run(
		{ tasks: [{ prompt: "opt-in-explicit", tools: ["read,bash"] }] },
		dir,
	);
	assert.equal(toolsFlagValue(explicitToolsArgv!), "read,bash");

	const [fullToolsetArgv] = await harness.run(
		{ readOnly: false, tasks: [{ prompt: "opt-in-full" }] },
		dir,
	);
	assert.equal(toolsFlagValue(fullToolsetArgv!), undefined);
});
