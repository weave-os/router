/**
 * Which coding agent loaded this extension: pi, or omp (oh-my-pi, a pi fork
 * that loads pi extensions through a compatibility layer).
 *
 * omp passes its own runtime as `pi.pi`; pi's ExtensionAPI has no such field.
 * Every session of one process shares one host, so the answer is recorded once,
 * from the first factory call, for the module-level config readers.
 */

export type Host = "pi" | "omp";

interface OmpRuntime {
	getAgentDir(): string;
}

let host: Host = "pi";
let ompAgentDir: string | undefined;

function ompRuntime(api: unknown): OmpRuntime | undefined {
	if (api === null || typeof api !== "object" || !("pi" in api)) return undefined;
	const runtime = api.pi;
	if (runtime === null || typeof runtime !== "object" || !("getAgentDir" in runtime)) return undefined;
	const getAgentDir = runtime.getAgentDir;
	return typeof getAgentDir === "function" ? { getAgentDir: () => String(getAgentDir.call(runtime)) } : undefined;
}

/** Record the host from the ExtensionAPI the factory received. */
export function detectHost(api: unknown): Host {
	const runtime = ompRuntime(api);
	if (runtime) {
		host = "omp";
		ompAgentDir = runtime.getAgentDir();
	}
	return host;
}

export function currentHost(): Host {
	return host;
}

export function isOmp(): boolean {
	return host === "omp";
}

/** omp's active agent directory (profile- and PI_CODING_AGENT_DIR-aware), or undefined under pi. */
export function ompAgentDirectory(): string | undefined {
	return ompAgentDir;
}

/** Test seam: force a host without an ExtensionAPI. */
export function setHostForTest(next: Host, agentDir?: string): void {
	host = next;
	ompAgentDir = agentDir;
}

type OmpEventHandler = (event: unknown, ctx: unknown) => unknown;
type EventSubscriber = (event: string, handler: OmpEventHandler) => void;

/**
 * Subscribe to an omp-only event (`before_subagent_spawn`, `session_stop`),
 * which pi's ExtensionAPI types do not declare. Handlers narrow their own event.
 */
export function onOmpEvent(api: { on: unknown }, event: string, handler: OmpEventHandler): void {
	if (typeof api.on !== "function") return;
	// pi's typed `on` overloads omit omp's events; omp dispatches them by name.
	const subscribe = api.on.bind(api) as EventSubscriber;
	subscribe(event, handler);
}
