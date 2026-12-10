/**
 * Environment, routing-knob presets, identity, and the static per-process
 * header policy shared by every part of the extension.
 *
 * The whole design hinges on one pi constraint: `before_provider_request` can
 * mutate the request body but cannot set HTTP headers (headers bind when the
 * Anthropic client is created, before the hook runs). So routing-knob headers
 * are *static per provider config*, i.e. static per process. Subagents are
 * separate processes, which is exactly why "quality for the main loop, speed
 * for subagents" maps cleanly onto process identity (`WEAVE_PI_SUBAGENT`).
 */

import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import type { ProviderModelConfig } from "@mariozechner/pi-coding-agent";
import { isOmp, ompAgentDirectory } from "./host.js";

/** Provider name. NOT "anthropic" — overriding the built-in provider hijacks the Claude OAuth token. */
export const PROVIDER_NAME = "weave";

export type Role = "main" | "subagent";

/** Children spawned by the dispatch tool run with WEAVE_PI_SUBAGENT=1. */
export function isSubagent(): boolean {
	return process.env.WEAVE_PI_SUBAGENT === "1";
}

/**
 * Whether a session is a subagent. pi subagents are dispatch-spawned processes
 * (WEAVE_PI_SUBAGENT); omp runs its task subagents in-process and reports each
 * session's kind on `ctx.agent`.
 */
export function isSubagentContext(ctx: unknown): boolean {
	if (isSubagent()) return true;
	if (ctx === null || typeof ctx !== "object" || !("agent" in ctx)) return false;
	const agent = ctx.agent;
	return agent !== null && typeof agent === "object" && "kind" in agent && agent.kind === "sub";
}

export function getRole(): Role {
	return isSubagent() ? "subagent" : "main";
}

function numEnv(name: string, fallback: number): number {
	const raw = process.env[name];
	if (raw === undefined || raw.trim() === "") return fallback;
	const n = Number(raw);
	return Number.isFinite(n) ? n : fallback;
}

// ---------- router endpoint ----------

/**
 * Router base URL — the ROOT, with no /v1 and no trailing slash. pi's
 * anthropic-messages provider uses @anthropic-ai/sdk, which appends /v1/messages
 * to this; a trailing /v1 would produce /v1/v1/messages and 404. Order:
 * WEAVE_ROUTER_URL env (children inherit it), then the installer-written
 * models.json baseUrl (so the extension always agrees with however the user
 * installed — hosted, --local, or custom), then the local default. Without the
 * models.json fallback, a hosted install with no env var would be silently
 * re-pointed at localhost. The /v1 strip on the models.json value keeps installs
 * written by an older installer (which appended /v1) working after an update.
 */
export function getRouterBaseUrl(): string {
	const env = process.env.WEAVE_ROUTER_URL?.trim();
	if (env) return env.replace(/\/v1\/?$/, "").replace(/\/+$/, "");
	const fromModels = readWeaveProvider().baseUrl?.trim();
	if (fromModels) return fromModels.replace(/\/v1\/?$/, "").replace(/\/+$/, "");
	return "http://localhost:8080";
}

// ---------- router key resolution ----------

/**
 * Agent config dir. omp reports its own (profile-aware) directory; pi honors
 * PI_CODING_AGENT_DIR (set for project-scope installs).
 */
export function getAgentDir(): string {
	const ompDir = isOmp() ? ompAgentDirectory() : undefined;
	if (ompDir) return ompDir;
	const env = process.env.PI_CODING_AGENT_DIR?.trim();
	if (env) return env.startsWith("~/") ? path.join(os.homedir(), env.slice(2)) : env;
	return path.join(os.homedir(), ".pi", "agent");
}

export function getKeyFilePath(): string {
	return process.env.WEAVE_ROUTER_KEY_FILE?.trim() || path.join(getAgentDir(), ".weave_router_key");
}

/** Persisted LSP preferences (per-language "don't offer again" dismissals). */
export function getLspPrefsPath(): string {
	return path.join(getAgentDir(), ".weave_lsp.json");
}

/**
 * Installer-written omp settings. omp keeps providers in YAML, which the
 * installer does not edit; this extension registers the provider itself from
 * this file and the key file.
 */
export const OMP_CONFIG_FILE = "weave-router.json";

interface WeaveProviderConfig {
	baseUrl?: string;
	apiKey?: string;
	email?: string;
	name?: string;
}

let cachedWeaveProvider: WeaveProviderConfig | undefined;

function stringField(value: object, key: string): string | undefined {
	const field: unknown = key in value ? Reflect.get(value, key) : undefined;
	return typeof field === "string" ? field : undefined;
}

function objectField(value: object, key: string): object | undefined {
	const field: unknown = key in value ? Reflect.get(value, key) : undefined;
	return field !== null && typeof field === "object" ? field : undefined;
}

/** pi: the `weave` block of models.json. omp: the weave-router.json sidecar. */
function parseWeaveProvider(raw: string): WeaveProviderConfig {
	const parsed: unknown = JSON.parse(raw);
	if (parsed === null || typeof parsed !== "object") return {};
	const block = isOmp() ? parsed : objectField(objectField(parsed, "providers") ?? {}, "weave");
	if (!block) return {};
	return {
		baseUrl: stringField(block, "baseUrl"),
		apiKey: stringField(block, "apiKey"),
		email: stringField(block, "email"),
		name: stringField(block, "name"),
	};
}

/** Read the installer-written provider settings (cached). */
function readWeaveProvider(): WeaveProviderConfig {
	if (cachedWeaveProvider) return cachedWeaveProvider;
	let result: WeaveProviderConfig = {};
	try {
		const file = path.join(getAgentDir(), isOmp() ? OMP_CONFIG_FILE : "models.json");
		result = parseWeaveProvider(fs.readFileSync(file, "utf-8"));
	} catch {
		/* no installer config — fall through to env/defaults */
	}
	// Cache only a successful, non-empty read. An empty result (file missing or no
	// weave block yet) must not be cached forever — a later install/write should be
	// picked up on the next call.
	if (result.baseUrl || result.apiKey) cachedWeaveProvider = result;
	return result;
}

/** Router key from WEAVE_ROUTER_KEY, else the installer-written key file, else models.json. */
export function resolveRouterKey(): string | undefined {
	const envKey = process.env.WEAVE_ROUTER_KEY?.trim();
	if (envKey) return envKey;
	try {
		const contents = fs.readFileSync(getKeyFilePath(), "utf-8").trim();
		if (contents) return contents;
	} catch {
		/* no key file — fall through */
	}
	return readWeaveProvider().apiKey?.trim() || undefined;
}

// ---------- identity ----------

export interface Identity {
	email?: string;
	name?: string;
}

let cachedIdentity: Identity | undefined;

/** Resolve identity from explicit environment variables, else the omp installer config. */
export function resolveIdentity(): Identity {
	if (cachedIdentity) return cachedIdentity;
	const installed: WeaveProviderConfig = isOmp() ? readWeaveProvider() : {};
	const email = process.env.WEAVE_USER_EMAIL?.trim() || installed.email?.trim();
	const name = process.env.WEAVE_USER_NAME?.trim() || installed.name?.trim();
	cachedIdentity = { email: email || undefined, name: name || undefined };
	return cachedIdentity;
}

// ---------- routing-knob presets ----------

export interface Knobs {
	alpha: number;
	speedWeight: number;
	outputCostRatio: number;
	expectedOutputTokens: number;
}

// Validated against the scorer: alpha + speedWeight <= 1.
//   main:       0.80 + 0.05 = 0.85  (quality-biased; first turn pins a high tier)
//   subagent:   0.25 + 0.45 = 0.70  (speed + cheap fan-out, isolated session)
//   compaction: 0.05 + 0.55 = 0.60  (cheapest — summarization is throwaway)
const MAIN_LOOP_KNOBS: Knobs = { alpha: 0.8, speedWeight: 0.05, outputCostRatio: 0.5, expectedOutputTokens: 3000 };
const FAST_CHEAP_KNOBS: Knobs = { alpha: 0.25, speedWeight: 0.45, outputCostRatio: 2.0, expectedOutputTokens: 1500 };
const COMPACTION_KNOBS: Knobs = { alpha: 0.05, speedWeight: 0.55, outputCostRatio: 3.0, expectedOutputTokens: 1000 };

/** Knobs for this process, with per-knob env overrides applied on top of the role preset. */
export function knobsForRole(role: Role): Knobs {
	const base = role === "subagent" ? FAST_CHEAP_KNOBS : MAIN_LOOP_KNOBS;
	return {
		alpha: numEnv("WEAVE_ROUTING_ALPHA", base.alpha),
		speedWeight: numEnv("WEAVE_ROUTING_SPEED_WEIGHT", base.speedWeight),
		outputCostRatio: numEnv("WEAVE_ROUTING_OUTPUT_COST_RATIO", base.outputCostRatio),
		expectedOutputTokens: numEnv("WEAVE_ROUTING_EXPECTED_OUTPUT_TOKENS", base.expectedOutputTokens),
	};
}

export function compactionKnobs(): Knobs {
	return { ...COMPACTION_KNOBS };
}

// ---------- header builders ----------

const KNOB_HEADER = {
	alpha: "x-weave-routing-alpha",
	speedWeight: "x-weave-routing-speed-weight",
	outputCostRatio: "x-weave-routing-output-cost-ratio",
	expectedOutputTokens: "x-weave-routing-expected-output-tokens",
} as const;

export function knobHeaders(k: Knobs): Record<string, string> {
	return {
		[KNOB_HEADER.alpha]: String(k.alpha),
		[KNOB_HEADER.speedWeight]: String(k.speedWeight),
		[KNOB_HEADER.outputCostRatio]: String(k.outputCostRatio),
		[KNOB_HEADER.expectedOutputTokens]: String(k.expectedOutputTokens),
	};
}

/** Value the router reads as this client. omp marks subagents in metadata.user_id instead. */
function clientApp(role: Role): string {
	if (isOmp()) return "omp";
	return role === "subagent" ? "pi-subagent" : "pi";
}

/** Identity + auth headers. The router authenticates off X-Weave-Router-Key (authHeader stays false). */
export function identityHeaders(role: Role, key: string): Record<string, string> {
	const id = resolveIdentity();
	const headers: Record<string, string> = {
		"X-Weave-Router-Key": key,
		"X-App": clientApp(role),
	};
	if (id.email) headers["X-Weave-User-Email"] = id.email;
	if (id.name) headers["X-Weave-User-Name"] = id.name;
	return headers;
}

/** The full static header set for this process's `weave` provider. */
export function providerHeaders(role: Role, key: string): Record<string, string> {
	return {
		...identityHeaders(role, key),
		...knobHeaders(knobsForRole(role)),
		// pi surfaces the routed model in its status bar (from x-router-model), so
		// opt out of the router's in-band "✦ Weave Router → …" badge — it arrives as
		// a separate text block that hides the answer in pi's renderer. (router #263)
		"X-Weave-Routing-Marker": "off",
	};
}

// ---------- model list ----------

/**
 * The one model pi's picker shows. The router picks the served model for every
 * request from the organization's enabled set, so concrete entries here only
 * advertised choices that were never honored, and went stale. /fm pins a model.
 * Deliberately not `weave-auto`: the router reads that as a routing-strategy
 * selector.
 */
export const WEAVE_AUTO_MODEL_ID = "auto";

/**
 * Request model sent for an `auto` turn. Installs selected it as pi's default
 * before `auto` existed, so the router sees the same requests as before: it
 * routes them, and serves this model as-is only where routing is off for the
 * caller. It is also the baseline `auto` savings are priced against.
 */
export const AUTO_WIRE_MODEL = "claude-sonnet-4-6";

/**
 * omp runs subagents in-process on the parent's provider, so the subagent knobs
 * ride on a second model whose own headers override the provider's main-loop
 * knobs. before_subagent_spawn moves weave/auto children onto it.
 */
export const WEAVE_SUBAGENT_MODEL_ID = "auto-subagent";

/** Maps `auto` (and omp's subagent entry) to AUTO_WIRE_MODEL; every other model id passes through unchanged. */
export function wireModelId(modelId: string): string {
	return modelId === WEAVE_AUTO_MODEL_ID || modelId === WEAVE_SUBAGENT_MODEL_ID ? AUTO_WIRE_MODEL : modelId;
}

const WEAVE_AUTO_MODEL: ProviderModelConfig = {
	id: WEAVE_AUTO_MODEL_ID,
	name: "Weave Router",
	reasoning: true,
	input: ["text", "image"],
	// Real cost is decided by the router per request and is unknown client-side.
	cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
	contextWindow: 1_000_000,
	maxTokens: 64000,
};

// Registered with explicit models (not left to models.json) so a dispatched
// child or a `pi -e` run without models.json still resolves weave/auto.
// The window is a starting value: each response's served-window header
// replaces it with the routed model's window.
export const WEAVE_MODELS: ProviderModelConfig[] = [WEAVE_AUTO_MODEL];

/** The models this host registers: omp adds the subagent-knob entry. */
export function weaveModels(): ProviderModelConfig[] {
	if (!isOmp()) return WEAVE_MODELS;
	return [
		WEAVE_AUTO_MODEL,
		{
			...WEAVE_AUTO_MODEL,
			id: WEAVE_SUBAGENT_MODEL_ID,
			name: "Weave Router (subagents)",
			headers: knobHeaders(knobsForRole("subagent")),
		},
	];
}

// ---------- dispatch / misc tunables ----------

export const ROUTED_MODEL_HEADER = (process.env.WEAVE_ROUTED_MODEL_HEADER || "x-router-model").toLowerCase();
export const ROUTED_PROVIDER_HEADER = "x-router-provider";
export const ROUTER_DECISION_HEADER = "x-router-decision";
/** Context window (tokens) of the model that actually served the routed response. */
export const ROUTED_CONTEXT_WINDOW_HEADER = "x-router-context-window";
/** Marker a headless child prints to stderr so the parent dispatch can read its routed model. */
export const ROUTED_MODEL_STDERR_PREFIX = "weave-routed-model:";

export const DISPATCH_CONCURRENCY = Math.max(1, numEnv("WEAVE_PI_DISPATCH_CONCURRENCY", 4));
export const MAX_SUBAGENTS = 8;
export const SUBAGENT_TIMEOUT_MS = Math.max(1000, numEnv("WEAVE_PI_SUBAGENT_TIMEOUT_MS", 600000));
export const DEFAULT_READONLY_TOOLS = ["read", "grep", "find", "ls"];

// ---------- LSP tunables ----------

/** Idle window before an unused language server is shut down. */
export const LSP_IDLE_MS = Math.max(10_000, numEnv("WEAVE_PI_LSP_IDLE_MS", 300_000));
export const LSP_REQUEST_TIMEOUT_MS = Math.max(1000, numEnv("WEAVE_PI_LSP_REQUEST_TIMEOUT_MS", 15_000));
/** Budget for `initialize` and the first query, which race the server's initial indexing pass. */
export const LSP_WARMUP_TIMEOUT_MS = Math.max(5000, numEnv("WEAVE_PI_LSP_WARMUP_TIMEOUT_MS", 60_000));
export const LSP_DIAGNOSTICS_WAIT_MS = Math.max(500, numEnv("WEAVE_PI_LSP_DIAGNOSTICS_WAIT_MS", 3000));
export const LSP_MAX_SERVERS = Math.max(1, numEnv("WEAVE_PI_LSP_MAX_SERVERS", 4));
export const LSP_MAX_REFERENCES = Math.max(1, numEnv("WEAVE_PI_LSP_MAX_REFERENCES", 100));

// Set by dispatch on children so a subagent reaches the parent's warm server
// pool over a local socket instead of cold-starting its own gopls. Internal:
// never set these yourself.
export const LSP_BROKER_ENV = "WEAVE_PI_LSP_BROKER";
export const LSP_BROKER_TOKEN_ENV = "WEAVE_PI_LSP_BROKER_TOKEN";

// Tools that let a subagent mutate the filesystem or run arbitrary commands.
// dispatch strips these from model-requested per-task `tools` (and downgrades
// readOnly:false's "all tools") unless WEAVE_PI_ALLOW_SUBAGENT_TOOLS=1, so a
// prompt-injected main loop can't silently escalate a read-only fan-out into
// writes/exec. The catastrophic-command gate in safety.ts is a separate, narrower
// backstop; this is the capability gate.
export const DANGEROUS_SUBAGENT_TOOLS = new Set(["bash", "edit", "write", "patch", "multiedit", "apply_patch"]);
