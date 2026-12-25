# Endpoint reference

| Endpoint                       | Format                                   |
| ------------------------------ | ---------------------------------------- |
| `POST /v1/messages`            | Anthropic Messages, routed               |
| `POST /v1/chat/completions`    | OpenAI Chat Completions, routed          |
| `POST /v1/responses`           | OpenAI Responses, routed ([request compatibility](#openai-responses-inference)) |
| `POST /v1beta/models/:action`  | Gemini `generateContent`, routed         |
| `POST /v1/route`               | Returns the decision (model, effort, provider, reason), no upstream call (full decisions are preview-only, see note below); `route_decision_format=compact` returns the upstream gateway contract (model, effort, thinking) ([docs](UPSTREAM_GATEWAY_SERVICE.md)) |
| `POST /v1/route/chat/completions` | `/v1/route` for an OpenAI Chat Completions body ([docs](UPSTREAM_GATEWAY_SERVICE.md#request-handling)) |
| `POST /v1/route/responses`     | `/v1/route` for an OpenAI Responses body ([docs](UPSTREAM_GATEWAY_SERVICE.md#request-handling)) |
| `POST /v1/route/usage`         | Reports a compact route turn's served model and Anthropic or OpenAI `usage` with the `x-weave-route-token` header returned by the compact route-decision endpoint; updates session switch history only, `202 {"applied": bool}` ([docs](UPSTREAM_GATEWAY_SERVICE.md#request-handling)) |
| `GET /v1/models` &nbsp;·&nbsp; `POST /v1/messages/count_tokens` | Anthropic passthrough |
| `GET /livez` &nbsp;·&nbsp; `GET /startupz` | process responsive check + completed initialization |
| `GET /health` &nbsp;·&nbsp; `GET /readyz` &nbsp;·&nbsp; `GET /validate` | responsive-check alias + dependency diagnostics + key check |
| `POST /v1/client-events`       | Harness CLI's `off`/`on`/`uninstall` report, or the Claude Desktop proxy's one-time `connected` report (`harness` = `claude_code`/`codex`/`opencode`/`pi`/`copilot`/`claude_desktop`); logged + exported as `router.harness_lifecycle` (`connected` as `router.harness_connected`), nothing stored |
| `GET /v1/sessions/:session_id/cost` | One session's committed cost + savings, scoped to your key's installation; `rk_` or `ra_` key ([docs](SESSION_COST.md)) |
| `GET /v1/analytics/routing-decisions` | **Deprecated.** Raw routing decisions as cursor-paginated NDJSON ([docs](ANALYTICS_EXPORT.md)) |
| `GET /v1/analytics/schema` &nbsp;·&nbsp; `GET /v1/analytics/models` | **Deprecated.** Export field dictionary + price book |

`POST /v1/route` and its `/v1/route/chat/completions` and
`/v1/route/responses` variants return a preview decision and serve nothing.
A `full` decision does not read or write session pins, and serving the turn
re-runs routing, including arm selection for that turn, so the served model
can differ from the previewed one. Check the served turn's `x-router-model`
header when the model matters. `route_decision_format=compact` is the
exception: it runs the same session-pin lookup as a served turn
([docs](UPSTREAM_GATEWAY_SERVICE.md#request-handling)).

Use `/startupz` for Cloud Run startup and `/livez` for its process responsive
check. The listener starts after artifact/client initialization and bounded
connection preparation. `/startupz` also pings PostgreSQL with a two-second
budget: failure returns 503, so Cloud Run withholds traffic and retries while
the process stays running. Provider preparation failures only log warnings.
`/livez` does not contact the database. Startup sends no prompts and performs no
embedding or HMM inference; it cannot guarantee the latency of first inference.
`/readyz` retains dependency diagnostics.

`POST /v1/messages/count_tokens` is a pre-flight the Anthropic SDK issues
before `/v1/messages`; a hard failure here blocks the call behind it.
A routing model ID, an upstream-gateway request, an installation holding a BYOK
gateway key, an installation or deployment that excludes `anthropic`, or a
request with no reachable Anthropic credential gets a local byte-length
estimate without an upstream call. Otherwise the upstream answer is
authoritative and gets five seconds, well inside the route timeout.
A transport error, that deadline, or a 408, 429 or 5xx (including 529) is
answered with the local estimate; client-fault statuses such as 400, 401 or
404 are replayed verbatim, and a deployment fault (provider not configured or
not implemented) stays an error.

Routed non-stream responses include `x-router-cost-usd`,
`x-router-cost-input-usd`, `x-router-cost-output-usd`,
`x-router-cache-read-tokens`, and `x-router-cache-creation-tokens`. Streaming
responses cannot carry the final cost in HTTP headers because headers flush
before usage is known; stream clients should read the `weave_cost` object on
the final Anthropic `message_delta` usage event.

## Model switches

On successful main-loop and tool-result responses, compare `x-router-model`
with the session's previous served model. When the router knows the previous
model and the base model changes, it adds `x-router-switch-reason` even with
terminal markers disabled. For example, a headless Messages client might see

```http
x-router-switch-reason: no_pin
x-router-switch-context: compact_continuation
```

The reason reports the planner's switch code (`no_pin`, `ev_positive`,
`tier_upgrade`, `pin_model_missing`, `hmm_confident_upgrade`, or
`hmm_phase_change`) when the fresh pick wins. `no_pin`
means the planner had no active model pin. Other values are `session_pin`
(including returning to a pin after rescue), `force_model`, `forced_pin_dropped`,
`route_selection` (other selections), and `fallback` (a different model served
in place of the original pick). `x-router-decision` retains the original decision.

The optional context reports the Claude continuation prefix in Messages user
history (`compact_continuation`), which may persist across turns, or an observed
history reduction (`history_trimmed`). Neither signal establishes cache loss
or why the pin was absent.

First turns, effort-only changes, suggestion mode and side requests omit these
headers. A stream that sends its HTTP headers before the first attempt also
omits them, since a subsequent retry could change the serving model.

## OpenAI Responses inference

`POST /v1/responses` performs routed inference. Use `POST /v1/route/responses`
to request the routing decision alone.

When the router translates a Responses request to Chat Completions, it omits
`truncation` and `include`, including `include: ["reasoning.encrypted_content"]`.
For requests that need to work across providers, send content directly as
message items where possible. An `item_reference` may require a native Responses
route. See [Responses API translation](RESPONSES_TRANSLATION.md) for supported
input and tool shapes.

## Routing-key attribution

`PUT /admin/v1/keys/:id/attribution` is admin-only and updates an active routing
key in the admin's installation. Send `{"kind":"pipeline","label":"Build"}`,
`{"kind":"project","label":"Games"}`, or `{"kind":"person"}` to clear the label.
Labels are trimmed; pipeline and project labels must contain 1–64 characters.

- `200`: returns the key with `attribution_kind` and, when set,
  `attribution_label`. Repeating the same values also returns `200`.
- `400`: invalid JSON, kind, or label.
- `404`: missing, revoked, non-routing, or cross-installation key.

`POST /admin/v1/keys` also accepts optional `attribution_kind` and
`attribution_label`; new keys default to `person`. Rotation copies attribution.

`GET /internal/v1/analytics/usage` accepts `group_by=attribution` in addition to
`user,api_key,served_model,requested_model`, which remain the default groups.

| Groups | Output |
| --- | --- |
| `user` | Person or unkeyed traffic keeps its resolved user; pipeline and project traffic has null user fields and is grouped by kind and label. |
| `attribution` | User fields are null. Person and unkeyed traffic share a bucket; pipeline and project traffic is grouped by kind and label. |
| `user,attribution` | Same as `user`. |
| Any of the above with `api_key` | Also groups by API key ID and name. |

Person and unkeyed rows omit `attribution_kind` and `attribution_label`.
The `emails` filter excludes pipeline and project traffic. The `api_key_ids`
filter returns attribution for selected pipeline and project keys even when
neither `user` nor `attribution` is grouped. Retagging between pages can change
bucket membership even with a fixed ingestion cutoff.
