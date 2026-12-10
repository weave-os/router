import assert from "node:assert/strict";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import test from "node:test";
import type { ExtensionAPI, ExtensionContext } from "@mariozechner/pi-coding-agent";
import { subagentModelPatterns } from "../src/auto-model.js";
import type * as Config from "../src/config.js";
import { AUTO_WIRE_MODEL, isSubagentContext, WEAVE_SUBAGENT_MODEL_ID, wireModelId } from "../src/config.js";
import { detectHost, isOmp, setHostForTest } from "../src/host.js";
import { registerMetadata } from "../src/metadata.js";

const ENV_KEYS = ["WEAVE_ROUTER_URL", "WEAVE_ROUTER_KEY", "WEAVE_ROUTER_KEY_FILE", "WEAVE_USER_EMAIL", "WEAVE_USER_NAME", "WEAVE_PI_SUBAGENT", "PI_CODING_AGENT_DIR"];

/** Run with a clean Weave environment and an omp agent directory, restoring both afterwards. */
async function withOmpAgentDir(run: (agentDir: string) => Promise<void>): Promise<void> {
	const agentDir = fs.mkdtempSync(path.join(os.tmpdir(), "weave-omp-host-"));
	const saved = ENV_KEYS.map((key) => [key, process.env[key]] as const);
	try {
		for (const key of ENV_KEYS) delete process.env[key];
		setHostForTest("omp", agentDir);
		await run(agentDir);
	} finally {
		setHostForTest("pi");
		for (const [key, value] of saved) {
			if (value === undefined) delete process.env[key];
			else process.env[key] = value;
		}
		fs.rmSync(agentDir, { recursive: true, force: true });
	}
}

/** config.ts caches installer reads per module instance; each test loads its own. */
async function freshConfig(label: string): Promise<typeof Config> {
	return import(`../src/config.js?host-test-${label}-${Date.now()}`);
}

test("detectHost recognizes omp's runtime and leaves pi's API on pi", () => {
	try {
		setHostForTest("pi");
		assert.equal(detectHost({ on() {} }), "pi");
		assert.equal(isOmp(), false);
		assert.equal(detectHost({ on() {}, pi: { getAgentDir: () => "/profiles/work/agent" } }), "omp");
		assert.equal(isOmp(), true);
	} finally {
		setHostForTest("pi");
	}
});

test("omp reads the router URL, key and identity from its own agent directory", () =>
	withOmpAgentDir(async (agentDir) => {
		fs.writeFileSync(path.join(agentDir, "weave-router.json"), JSON.stringify({
			baseUrl: "https://router.example.invalid/v1/", email: "dev@example.invalid", name: "Developer",
		}));
		fs.writeFileSync(path.join(agentDir, ".weave_router_key"), "rk_omp_test\n");
		const config = await freshConfig("sidecar");
		assert.equal(config.getAgentDir(), agentDir);
		assert.equal(config.getRouterBaseUrl(), "https://router.example.invalid");
		assert.equal(config.resolveRouterKey(), "rk_omp_test");
		const headers = config.identityHeaders("main", "rk_omp_test");
		assert.equal(headers["X-App"], "omp");
		assert.equal(headers["X-Weave-User-Email"], "dev@example.invalid");
		assert.equal(headers["X-Weave-User-Name"], "Developer");
	}));

test("omp ignores a pi models.json and environment identity wins over its sidecar", () =>
	withOmpAgentDir(async (agentDir) => {
		fs.writeFileSync(path.join(agentDir, "models.json"), JSON.stringify({ providers: { weave: { baseUrl: "https://pi.example.invalid" } } }));
		fs.writeFileSync(path.join(agentDir, "weave-router.json"), JSON.stringify({ email: "sidecar@example.invalid" }));
		process.env.WEAVE_USER_EMAIL = "env@example.invalid";
		const config = await freshConfig("precedence");
		assert.equal(config.getRouterBaseUrl(), "http://localhost:8080");
		assert.equal(config.resolveIdentity().email, "env@example.invalid");
	}));

test("omp registers a subagent model whose headers carry the subagent knobs", () =>
	withOmpAgentDir(async () => {
		const config = await freshConfig("models");
		const models = config.weaveModels();
		assert.deepEqual(models.map((model) => model.id), ["auto", WEAVE_SUBAGENT_MODEL_ID]);
		assert.deepEqual(models[1].headers, config.knobHeaders(config.knobsForRole("subagent")));
		setHostForTest("pi");
		assert.deepEqual(config.weaveModels().map((model) => model.id), ["auto"]);
	}));

test("both Weave auto entries send the auto wire model", () => {
	assert.equal(wireModelId("auto"), AUTO_WIRE_MODEL);
	assert.equal(wireModelId(WEAVE_SUBAGENT_MODEL_ID), AUTO_WIRE_MODEL);
	assert.equal(wireModelId("claude-opus-4-8"), "claude-opus-4-8");
});

test("subagent spawns move only weave/auto selectors onto the subagent model", () => {
	assert.deepEqual(subagentModelPatterns(["weave/auto"]), ["weave/auto-subagent"]);
	assert.deepEqual(subagentModelPatterns(["weave/auto:high", "anthropic/claude-opus-4-8"]), ["weave/auto-subagent:high", "anthropic/claude-opus-4-8"]);
	assert.equal(subagentModelPatterns(["weave/auto-subagent", "weave/autox", "openai/gpt-5.2"]), undefined);
});

test("subagent context comes from omp's agent kind or pi's child environment", () => {
	const previous = process.env.WEAVE_PI_SUBAGENT;
	try {
		delete process.env.WEAVE_PI_SUBAGENT;
		assert.equal(isSubagentContext({ agent: { kind: "sub" } }), true);
		assert.equal(isSubagentContext({ agent: { kind: "main" } }), false);
		assert.equal(isSubagentContext({}), false);
		process.env.WEAVE_PI_SUBAGENT = "1";
		assert.equal(isSubagentContext({}), true);
	} finally {
		if (previous === undefined) delete process.env.WEAVE_PI_SUBAGENT;
		else process.env.WEAVE_PI_SUBAGENT = previous;
	}
});

test("an in-process omp subagent pins on its own session, the main loop on pi:", async () => {
	const previous = process.env.WEAVE_PI_SUBAGENT;
	let hook: ((event: { payload: unknown }, ctx: ExtensionContext) => unknown) | undefined;
	const api = {
		on: (event: string, handler: (event: { payload: unknown }, ctx: ExtensionContext) => unknown) => {
			if (event === "before_provider_request") hook = handler;
		},
	} as unknown as ExtensionAPI;
	const context = (kind: string, sessionId: string) => ({ agent: { kind }, sessionManager: { getSessionId: () => sessionId } }) as unknown as ExtensionContext;
	try {
		delete process.env.WEAVE_PI_SUBAGENT;
		registerMetadata(api);
		assert.ok(hook);
		assert.deepEqual(hook({ payload: {} }, context("sub", "child-1")), { metadata: { user_id: "subagent:child-1" } });
		assert.deepEqual(hook({ payload: {} }, context("main", "parent-1")), { metadata: { user_id: "pi:parent-1" } });
	} finally {
		if (previous === undefined) delete process.env.WEAVE_PI_SUBAGENT;
		else process.env.WEAVE_PI_SUBAGENT = previous;
	}
});
