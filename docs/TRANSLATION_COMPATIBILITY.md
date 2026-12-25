# Translation compatibility

The router derives a `TranslationRequirements` value at ingress before it
scores a model. It is separate from quality hints: `HasTools` and `HasImages`
can still influence model quality, while requirements describe semantics that
must survive the selected wire-format path.

Current requirements cover source format and endpoint, function/custom tools,
reasoning replay and signatures, media, citations/search, structured output,
prompt-cache controls, and detailed usage. The initial hard checks are native
Responses extension unions, native Gemini ingress, and image input on known
text-only models.

`RestrictedToolCallers` records an Anthropic tool's `allowed_callers` when
the array names any caller other than `direct`. An omitted field and
`["direct"]` add no requirement. Mixed direct/programmatic caller
lists retain the requirement because translation would otherwise remove the
programmatic calling guidance. Native Anthropic emission preserves caller names,
including both `code_execution_20260120` and `code_execution_20260521`.
An empty or malformed explicit `allowed_callers` value also requires native
preservation so its upstream validation is not bypassed by dropping the field.

In `enforce` mode this requirement uses the existing Anthropic-native provider
constraint. In `off` and `shadow` it records the
`restricted_tool_callers_native_required` diagnostic for incompatible providers
and does not filter providers on its own. When another requirement already
enforces the plan, for example a search turn that keeps `CitationsOrSearch`,
providers are still filtered and this diagnostic is marked enforced with the
rest of the plan.
It remains set when search scoping releases the separate `CitationsOrSearch`
requirement on an advertised-only turn. Native tool declarations and other
requirements keep their existing rollout behavior.

Anthropic describes `allowed_callers` as model guidance, not a hard API
restriction. This compatibility requirement preserves that guidance; it does
not enforce which caller actually invokes a tool. See
[programmatic tool calling](https://platform.claude.com/docs/en/agents-and-tools/tool-use/programmatic-tool-calling).

`ToolSubset` records an OpenAI chat request whose
`tool_choice: {"type": "allowed_tools", ...}` restricts the model to a
non-empty set of named tools, in either `auto` or `required` mode — a
one-tool subset keeps the requirement too, because cross-format emitters
classify `allowed_tools` as unrecognized and would drop the restriction
(and forcing the single tool would also change `auto` semantics). Anthropic
emission has no subset form, and Gemini emission currently drops
`allowed_tools`, so in `enforce` mode the requirement selects the
OpenAI-compatible family through the same source-native constraint the
other requirements use; in `off` and `shadow` it records the
`tool_subset_native_required` diagnostic without filtering providers. Both
OpenAI-family emission paths preserve the restriction — chat emission
passes `allowed_tools` through and Responses emission maps it to the
native Responses `allowed_tools` form — so the family constraint is
truthful. The Gemini exclusion reflects today's emitter; if Gemini
`allowed_tools` emission lands, required-mode subsets can be revisited.
Responses ingress does not set this requirement yet.

Responses-specific projection, passthrough and stream translation behavior is
described in [RESPONSES_TRANSLATION.md](RESPONSES_TRANSLATION.md).

An upstream decrypts a reasoning item only under the account and model that
produced it, and a rejected replay ends the client session. The signature the
router mints therefore carries a scope fingerprint of provider, wire model,
normalized endpoint (case, trailing slash and default port ignored) and the
credential's stable principal, and the next turn replays reasoning only when
the scope matches. The principal is never the per-request bearer: a refreshed
workload-identity token still decrypts the same items. Without a request
credential the provider adapter's deployment principal stands in, and a
principal derived from key material is appended verbatim instead of being
passed through a fast hash.

## Rollout modes

`ROUTER_TRANSLATION_COMPATIBILITY_MODE` is validated at startup:

| Mode | Behavior |
| --- | --- |
| `off` | Restores pre-compatibility broad eligibility. Use only as an emergency rollback. |
| `shadow` | Emits the same compatibility diagnostics without changing broad candidate pools. Native-only safety paths remain constrained. |
| `enforce` | Applies declared semantic requirements as provider/model candidate filters. |

Native Responses requirements select the OpenAI-compatible family and forward
the original client body with only the routed model changed. This preserves
custom, namespace, built-in, and unknown Responses unions instead of reducing
them to function tools. Gemini ingress normally selects a native provider.
Antigravity can route across providers, but a `cachedContent` (`cached_content`)
reference requires native Gemini in every rollout mode. The reference is sent
unchanged; the router does not fetch or copy cached inputs. If there is no
eligible native provider, the router returns a compatibility error without
dispatching to a provider that would omit the cached context.

## Observability

`translation.compatibility` OTel log records use stable requirement codes and
include source format, target family, rollout mode, and whether the exclusion
was enforced. `translation.transform` records describe Responses ingress
outcomes. Paths/reasons remain trace/log detail only; prompts, tool schemas,
arguments, media, and credentials are never attached.

The first rollout should remain in `shadow` until observed exclusions have a
declared code and representative conformance coverage. Move back to `shadow`
or `off` before reverting a binary if broad enforcement causes an incident.

## Streaming translation invariants

The cross-format stream translators in `internal/translate` keep these wire
rules; each is pinned by a translate unit test that fails when it is broken.

- A stream succeeds only on an explicit upstream terminal (finish reason or
  `[DONE]`); toward an Anthropic client, an OpenAI-shaped `error` frame or
  `finish_reason: "error"` is an upstream failure instead. Its status is a
  numeric `error.code` in 400-599, else the status OpenAI uses for a known
  `error.code` or `error.type` (`rate_limit_exceeded`, `insufficient_quota`
  and `rate_limit_error` 429; `context_length_exceeded` and
  `invalid_request_error` 400; `authentication_error` 401;
  `permission_error` 403; `not_found_error` 404), else 502. Before any output
  it is returned as an upstream error with that status, so failover treats it
  like the same HTTP status; after output the client receives an Anthropic
  `error` event typed from that status as below. EOF before any output defers
  to failover; EOF after output emits an error event instead of a clean
  `end_turn`.
- An upstream error status that arrives after the SSE prelude is committed is
  surfaced as an Anthropic `error` event (429 `rate_limit_error`, 503
  `overloaded_error`, other 4xx `invalid_request_error`, else `api_error`).
  The relayed error body is bounded.
- Output progress for the stall watchdog fires on text (including
  whitespace-only text), streamed reasoning, tool-call deltas and the
  terminal finish, never on role-only, null or usage-only keepalives.
- A turn with a `tool_use` block always ends with `stop_reason: tool_use`; a
  `tool_calls` finish with no surviving tool block is demoted to `end_turn`.
- The router never synthesizes a `tool_use` block: a turn with no surviving
  tool call reaches the client as the upstream produced it.
- Anthropic thinking reaches Chat clients as `reasoning_content`, streamed as
  `delta.reasoning_content`. The thinking signature and `redacted_thinking`
  have no Chat field and are dropped.
- Gemini 3.x signs only the first function call in a turn; that signature is
  replayed on every later call, carried in the OpenAI tool-call id.
