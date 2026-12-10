/**
 * Registers the `weave` provider with the per-process header policy.
 *
 * Re-registered on each `session_start` (and once at load) so the right knob
 * headers are always live and the provider survives `/reload`. We register a
 * new provider named "weave" rather than overriding the built-in "anthropic"
 * provider — overriding "anthropic" would hijack the Claude OAuth token.
 */

import type { ExtensionAPI, ProviderModelConfig } from "@mariozechner/pi-coding-agent";
import {
	getRole,
	getRouterBaseUrl,
	isSubagent,
	PROVIDER_NAME,
	providerHeaders,
	resolveRouterKey,
	weaveModels,
} from "./config.js";
import { isOmp } from "./host.js";

/**
 * omp's keyless-provider marker: its anthropic transport sends no
 * Authorization for this key, which keeps that header free for BYOK just as
 * pi's authHeader:false does.
 */
const OMP_NO_AUTH_KEY = "N/A";

export interface ContextWindowOverride {
	modelId: string;
	contextWindow: number;
}

function modelsForContextWindow(override?: ContextWindowOverride): ProviderModelConfig[] {
	const models = weaveModels();
	if (!override) return models;
	return models.map((model) =>
		model.id === override.modelId ? { ...model, contextWindow: override.contextWindow } : model,
	);
}

/** Register the Weave provider, optionally using the router-confirmed active context window. */
export function registerWeave(pi: ExtensionAPI, contextWindowOverride?: ContextWindowOverride): void {
	const key = resolveRouterKey();
	const role = getRole();

	if (!key) {
		// The main loop can still run off the installer-written models.json
		// provider. A subagent MUST apply the speed/cheap knobs, so a missing
		// key there is fatal rather than silently routing on quality knobs.
		if (isSubagent()) {
			throw new Error(
				"Weave Router: no router key found (set WEAVE_ROUTER_KEY or write ~/.pi/agent/.weave_router_key).",
			);
		}
		return;
	}

	pi.registerProvider(PROVIDER_NAME, {
		name: "Weave Router",
		// Root URL, no /v1: the anthropic-messages provider uses @anthropic-ai/sdk,
		// which appends /v1/messages to baseUrl. A /v1 here yields /v1/v1/messages.
		baseUrl: getRouterBaseUrl(),
		// Planted to satisfy pi's "is auth configured" check. The router ignores
		// it (auth runs off X-Weave-Router-Key); authHeader:false keeps
		// Authorization free for BYOK.
		apiKey: isOmp() ? OMP_NO_AUTH_KEY : key,
		api: "anthropic-messages",
		authHeader: false,
		headers: providerHeaders(role, key),
		models: modelsForContextWindow(contextWindowOverride),
	});
}
