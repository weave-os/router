# Upstream gateway service mode

An enterprise AI gateway can call the router server-to-server. Developers keep
authenticating to their gateway as they do today. When one picks a routing
model such as `weave-auto` in Claude Code, the gateway asks the router which
concrete model and effort to use, then serves the turn itself.

```text
Claude Code ──▶ upstream gateway ──(signed JWT, POST /v1/route, weave-auto)──▶ router
                     ▲                                                        │
                     └──────────── { model, effort?, thinking? } ─────────────┘
```

This decision-only surface is the default. An issuer can also be allowed on
`/v1/messages`, where the router serves the turn and calls back into the
gateway through the installation's provider keys (for example
`auth_type=wif`); see `surfaces` in
[CONFIGURATION.md](CONFIGURATION.md#upstream-gateway-service-mode).

Configuration is in [CONFIGURATION.md](CONFIGURATION.md#upstream-gateway-service-mode).

## Inbound authentication

The gateway sends `Authorization: Bearer <jwt>`, a short-lived JWT it signs
itself. Each issuer entry gets its verification keys one of two ways:

- **OIDC discovery** (`issuer_url`). The gateway is its own OIDC issuer and
  keys come from its discovery document (`jwks_uri`). Both endpoints must
  use HTTPS and resolve to public addresses. The router connects directly
  and refuses redirects. This applies in self-hosted deployments too, even
  when provider traffic can reach private origins. For a private issuer,
  use static public keys instead.
- **Static public keys** (`issuer` plus `public_keys`). The gateway hands over
  one or more PEM public keys and the router never fetches anything. `iss`
  can be any fixed string, for example `example-gateway`.

The router accepts the token when:

- `iss` matches a configured `issuer_url` or `issuer` exactly;
- the signature verifies against that issuer's key for the header `kid`,
  using an allowed asymmetric algorithm;
- `aud` contains the configured audience and `sub` is an allowed subject;
- `exp` and `iat` are present, `exp - iat` is within `max_lifetime`, and
  `exp`, `iat` and `nbf` hold within the issuer's `leeway` (30s by default,
  at most 5m).

Audience is the configured string only; the request's `Host` plays no part.
A token minted for one audience therefore verifies on every router host whose
configuration lists that audience.

Key retrieval sits behind the `auth.OIDCKeySet` port (`internal/oidcjwks`
implements it), so another inbound method can plug in without touching the
middleware. Keys are refreshed every 10 minutes, and at once (at most once a
minute) for an unknown `kid`. If a refresh fails, keys the issuer last served
keep verifying for up to 24 hours; an unknown `kid`, older keys, or a
discovery document naming another issuer fail closed.

### Static public keys

Each `public_keys` entry is a PEM `PUBLIC KEY` (SubjectPublicKeyInfo) or
`RSA PUBLIC KEY` (PKCS #1) block. RSA keys under 2048 bits, malformed PEM and
repeated keys abort boot. Pin `algorithms` to what the gateway signs with,
for example `["RS256"]`.

A key's `kid` is its fingerprint:
`SHA256:<base64url(sha256(DER SubjectPublicKeyInfo))>`. The router computes
it from the configured PEM, so there is nothing else to configure. It matches
the header `kid` on the decoded digest, so padded or unpadded base64url and
standard base64 all work; a `kid` without the `SHA256:` prefix, or one for
another configured key, fails.

To rotate, add the new key alongside the old one, let the gateway switch to
it, then remove the old key. Both verify while both are listed.

A gateway minting a fresh token per call should keep `exp - iat` at about
5 minutes. Set `max_lifetime` to that lifetime so longer-lived tokens are
refused, and use `leeway` only for clock skew between the two sides.

### Installation binding

The issuer entry names an existing session issuer (`session_issuer_kid`). That
binds the gateway to one installation: its routing policy, allowed models,
provider keys, spend caps and billing apply, and revoking the issuer turns the
gateway off. A static-key gateway signs with its own keys, so register a
dedicated session issuer for the binding and keep its private key out of
circulation; `rs_` tokens it signs would also run in gateway mode.

Gateway mode follows the bound issuer, not the token format. A delegated
session token (`rs_`) signed by a session issuer that a configured gateway is
bound to gets every protection below, and its `sub` is the session. `rs_`
tokens from other issuers and ordinary router keys (`rk_`) never enter this
mode.

## Request handling

- **Surface.** The issuer's `surfaces` decide where the credential is
  accepted. `route` (the default) is `POST /v1/route`,
  `POST /v1/route/chat/completions`, `POST /v1/route/responses` and their
  usage callback `POST /v1/route/usage`. `messages` is
  `POST /v1/messages` and `POST /v1/messages/count_tokens` (Claude Code counts
  tokens before a turn; the router answers it with a local estimate and never
  calls upstream). Anything else returns `upstream_gateway_surface_rejected`.
- **Decision.** `/v1/route` takes the Anthropic Messages body the client sent
  and returns a decision. `/v1/route/chat/completions` takes an OpenAI Chat
  Completions body and `/v1/route/responses` an OpenAI Responses body
  (`input` as a string or item list, plus optional `instructions`); both
  route exactly like `/v1/route` and return the same decision shapes, so a
  gateway can send the body in whichever format its client used. The
  requested effort is read from `output_config.effort`, `reasoning_effort` or
  `reasoning.effort` respectively, and `reasoning_effort: "none"` (or
  `reasoning.effort: "none"`) is the equivalent of Anthropic
  `thinking: {"type":"disabled"}`. The router makes no upstream call, and the prompt is
  used only to route. Routing models such as `weave-auto-efficient` and
  `weave-auto-beta` (on the beta host) are selected by the request's `model`,
  with the same admission rules as other clients. The response shape is set by
  the organization's `route_decision_format` flag override: `full` (the
  default) returns `model`, `effort`, `provider` and `reason`; `compact` is the
  gateway contract below. Set `compact` on the gateway's organization. In
  `full`, route-handler errors on the OpenAI paths use the OpenAI error
  envelope, and a body with no readable `messages` or `input` gets `400`.
  Middleware rejections such as rate limits keep their `error.code` and
  `error.message` shape. A `full` decision is a preview: it does not read or
  write session pins (see **Session pins** below), and serving the turn
  re-runs routing, so per-turn arm selection can return a different arm than
  the previewed decision. Compact decisions run the pin lookup a served turn
  runs.
- **Compact decision.** The response is only `model`, an optional `effort` and
  an optional `thinking` object. `model` is one of the organization's
  `route_decision_models` flag override (comma-separated catalog model IDs;
  default every model this deployment serves, Claude and open models alike;
  read from the stored organization overrides only, so an
  `x-weave-flag-overrides` header cannot change it):
  routing and pin reuse are limited to that list (intersected with the
  installation's `AllowedModels`), and an installation that allows none of
  them gets `503 no_decision`. Widen the list only when the gateway can serve
  the added models. A gateway that serves only Claude must set an explicit
  Claude list, such as
  `claude-opus-5-5,claude-sonnet-5-5,claude-haiku-5-5`; without one it can get
  any model the installation's `AllowedModels` permits. Because
  the gateway serves the turn, a decision-only request is not narrowed to the
  providers the router could translate the Anthropic request for (for example
  a request with a native web search tool), but model capability limits such
  as image input and custom tools still apply, and provider eligibility still
  follows the installation's own credentials. An installation's route-decision model map
  (`GET`/`PUT /admin/v1/route-decision-models`, body
  `{"model_aliases":{"<catalog model id>":"<returned name>"}}`) replaces the
  flag list without a deploy: its keys are the model list and `model` is
  returned under the mapped name, for a gateway whose names differ from the
  catalog's (for example catalog `gpt-6-luna` returned as
  `openai-gpt-6-luna`). Map a model to itself to keep its catalog name, and
  send `{}` to fall back to the flag list. A model the map does not name, picked
  on the installation's BYOK gateway key, is returned under that key's
  `model_aliases` name, so the gateway gets its own names back without a map,
  unless that name is ambiguous (another model's catalog id or returned name).
  `x-weave-allowed-models` accepts
  both kinds of returned name and translates them back to catalog models. Routing, pins, pricing, telemetry
  and the `effort`/`thinking` mapping below keep using the catalog model.
  Keys must already be in the router's catalog and deployed roster; the map
  renames and selects models but cannot add a model the router does not
  serve. `effort` is the router's own effort when it chose one,
  otherwise the request's effort field for its route (`output_config.effort`,
  `reasoning_effort` or `reasoning.effort`; even with thinking off)
  clamped to the model and mapped to `low`, `medium`, `high`, `xhigh` or
  `max`, and is omitted when neither exists or the level has no contract
  equivalent (the gateway then uses `medium`). A model without reasoning
  levels (most open models) never gets an `effort`, an effort the model does
  not support is omitted, and an effort-suffixed
  roster arm such as `<model>:low` is returned as its base model with that
  effort. A model without adaptive
  thinking never gets a `thinking` object.
  `thinking` is present only when the request turned thinking off: it is the
  model's off mode (`between_tools` for Sonnet or `disabled` for Haiku, with
  effort capped at `high`), or it is omitted, with effort `low`, for Opus,
  which only thinks adaptively. This matches what the router sends upstream
  when it serves the same turn on `/v1/messages`.
- **Session pins.** In compact mode `/v1/route` runs the same pin lookup and
  write as a served turn, so a session stays on its model while the pin
  holds. Under the HMM strategy the returned model is recorded as the turn's
  served model on the session's switch history, with no token usage and no
  telemetry row, so the next turn can stay on it. A Claude Code prompt
  suggestion gets a decision but is not recorded on that history, so it
  cannot move the conversation to another model. A model switch never runs
  the history summarizer, so the route makes no inference call. Until the
  gateway reports the turn's usage on `/v1/route/usage`, usage-based pin
  decisions see no cache reads. `full`
  decisions do not read or write pins. The `Policy router decided` log line
  carries `requested_model` (the `weave-*` selector) and `installation_id`.
- **Force controls.** Compact `/v1/route` honours `x-weave-force-model` and
  the `/force-model`, `/unforce-model` and `/router-feedback` chat commands
  as `/v1/messages` does, including the session's force pin. A command turn
  returns a routing decision, not a text reply. A command naming a model
  `/v1/route` can't return is ignored; a header force to such a model is
  `503 no_decision`, so the gateway uses its default model. Both rules also
  apply to a model outside the request's `x-weave-allowed-models`; a stored
  force pin outside that list is not served that turn but stays for later
  turns. A forced turn with a session gets an `x-weave-route-token`; its
  callback updates the session's force-model history and writes the same
  telemetry row as a forced `/v1/messages` turn.
- **Usage callback.** When a compact HMM decision is recorded on the
  session's switch history, or a forced turn has a session, the `/v1/route`
  response carries an `x-weave-route-token` header (valid for 1 hour; the
  JSON body is unchanged). The token is a signed reference holding only its
  issuer, expiry and a random route ID. The decision state, the telemetry
  fields and the decision-time key and user are stored server-side in
  `router.route_decisions` and swept after expiry. If that write fails, the
  decision is returned without a token. It is never issued for `full` decisions,
  hard-pinned or caller-model passthrough turns, other strategies, or
  `/v1/messages`, and only when `ROUTER_PI_HANDOFF_SECRET` is configured.
  After inference the gateway sends `POST /v1/route/usage` with the same
  `Authorization`, the token echoed in the `x-weave-route-token` request
  header, and the Anthropic Messages response fields as-is:
  `{"model": "...", "stop_reason": "...", "usage": {"input_tokens": 0,
  "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0,
  "output_tokens": 0}}`. Unknown fields are ignored, so the whole
  non-streaming response body can be forwarded; for a stream, send
  `message_start`'s `model` and `usage` merged with the final
  `message_delta`'s `usage` and `stop_reason`. An OpenAI response body works
  the same way whichever route took the decision: a Chat Completion
  (`usage.prompt_tokens`, `completion_tokens`,
  `prompt_tokens_details.cached_tokens`; `choices[0].finish_reason: "length"`
  marks the output limit; for a stream, the final chunk's `usage` with the
  last `finish_reason`) or a Response (`object: "response"`,
  `usage.input_tokens`, `output_tokens`, `input_tokens_details.cached_tokens`;
  `incomplete_details.reason: "max_output_tokens"` marks the output limit; for
  a stream, the terminal event's `response`, including `response.incomplete`).
  When the usage is applied, a Response's top-level `id` links that response
  to the decision's session for 1 hour. The link is scoped to what made the
  decision: the installation, the credential, its session (an `rs_` token's
  signed session or the gateway's session header) and its serving release. A
  later `/v1/route/responses` turn from the same scope whose
  `previous_response_id` names it keeps that session (and its pin) even when
  it sends only the new input instead of the full history; it is not counted
  as a client trimming its history. An unknown or expired ID, a turn from
  another scope, or a turn with session pinning off derives the session from
  the turn as usual.
  Cached tokens are recorded as
  cache reads and the rest of the prompt as uncached input; cached tokens
  above the prompt total are `400 invalid_request`. `model` is the model that
  actually served. A name that resolves, through the installation's
  route-decision aliases and gateway alias map, to a different route-decision
  model the request may use is recorded as a fallback under that model's
  own provider, so its cache counts keep that provider's convention; any other name,
  including a provider-native ID, is recorded as the decided model. When
  more than one of the installation's providers can serve the recorded model,
  the routed provider keeps the turn. The optional top-level `served_by`
  names the router provider ID of the endpoint that actually served it (for
  a gateway, `anthropic_gateway` or `openai_gateway`); it is honoured only
  when the router kept the reported `model`, the request may use that provider
  and it serves that model, and is ignored otherwise, so a wrong value never drops the usage.

  For effort-aware reporting, add the optional top-level `applied_effort`
  from the **final successful outbound request** after overrides, retries
  and fallbacks. Read `output_config.effort` for Messages, `reasoning_effort`
  for Chat Completions or `reasoning.effort` for Responses. For example,
  if the gateway used medium effort despite a high recommendation, send
  `{"model":"claude-sonnet-5-5","applied_effort":"medium","usage":{"input_tokens":120,"output_tokens":45}}`.
  Omit the field when the actual setting is unknown or the provider chose its
  default. Report the exact setting supported by the served model, such as
  `low`, `medium`, `high`, `xhigh` or `max`. For OpenAI models that support
  them, report explicit `none` (for example, a GPT-5.6 tool turn) or
  `minimal` (for example, GPT-5) verbatim. The router accepts effort only
  when it keeps the reported model and any supplied `served_by` provider.
  A blank or non-string `served_by` invalidates the effort.

  Existing callbacks can support effort estimates without any new fields.
  The `router.upstream` span carries at most one gateway effort attribute:

  - `routing.gateway_applied_effort` records a valid `applied_effort`,
    including on an accepted fallback or provider change. Only telemetry
    rows with `effort_source=gateway_report` identify `effort_sent` as
    gateway-confirmed.
  - `routing.gateway_recommended_effort` is an estimate when `applied_effort`
    is absent, the router accepts the reported model as the original decision
    model, and `served_by` is absent or matches the original provider. It uses
    the supported `effort` returned in that turn's compact response after
    thinking and model limits. A decision without a stored wire effort has
    no estimate. The estimate leaves saved effort fields intact.

  Supplying an empty, null, malformed or unsupported `applied_effort` suppresses
  both attributes, as does a rejected model or provider. The router still
  records usage in these cases.

  The router writes the counts, the served model and the turn end onto the
  switch-history row (the force-model history row for a forced turn), and `stop_reason: "max_tokens"` marks the output limit.
  When the reported model is a different base model from the decided one, the row has no active pin, and the write advances the row's turn end, the router also clears the decided model's policy band from that row, so the next turn is not compared against a band that belonged to another model.
  It writes one telemetry row per decision and no usage or billing row. The
  first callback from the owning installation consumes the stored decision,
  so a repeat writes nothing. The switch-history write applies atomically
  only while the row still holds this decision. The response is
  `202 {"applied": true|false}` with an `X-Request-Id`; `applied` is `false`
  when the session has a newer decision, the callback is a repeat, the
  stored decision has expired, or the decision was for a prompt suggestion
  on a turn that was not forced. Errors
  use the envelope below: `400 invalid_request` (missing token header,
  malformed body, missing `model` or `usage`, a negative or non-integer
  count), `401` and `403` as on `/v1/route`, `404 route_not_found` (token
  expired, invalid, or issued to another installation), `429 rate_limited`
  with `Retry-After` and `503 unavailable` (the history store failed).
  Callbacks have their own per-installation bucket, the same size as
  `route_requests_per_minute`, shared across hosts. Retry only on `429` or
  `5xx`.
- **Errors.** In compact mode every error after authentication is
  `{"error":{"code","message"}}`, plus `beta_url` on
  `421 misdirected_serving_channel`. A rejected body (`400`, or `413` over
  32 MB) is always `invalid_request`; so is a body without `model` or with
  no `messages` (no `input` on `/v1/route/responses`), and a Responses body
  the router cannot read. A `model` that is neither `auto` nor a `weave-*`
  routing model is `403 routing_model_not_permitted` rather than being
  silently re-routed.
  Routing failures are `503 no_decision`,
  so the caller falls back to its default model. When Weave credits are off
  and none of the organization's own keys or plans can serve the request, the
  decision is `402 weave_credits_disabled`, the same refusal normal serving
  returns, with `x-should-retry: false`. The caller should surface it rather
  than fall back, because no retry can fund the turn. In `full` mode, and for
  refusals written before the organization's flag overrides load (an invalid
  key, a gateway surface or hop refusal), errors keep their existing body and
  a nested `error` object gains `error.code` (its `type`, or `no_decision` /
  `invalid_request` when it has none), so one parser reads both shapes. A
  missing or invalid key is `401 invalid_api_key` in both modes.
- **Credential isolation.** After verification the router removes
  `Authorization`, `x-api-key` and the router-key header from the request, so
  the inbound token can never be copied onto an upstream call.
- **Session.** An `rs_` token's signed `sub` is the session and keys pins.
  For a gateway JWT the session ID comes from the configured `session_headers`,
  then `X-Claude-Code-Session-Id`. A request without one is served unpinned.
  Session pins and blind experiments work as they do for other clients.
- **Identity.** No end-user email is stored or forwarded. Client-supplied
  identity (`X-Weave-User-Email`, `X-Weave-User-Name`, Claude Code account,
  device and email in `metadata.user_id`) is dropped, and the turn is
  unidentified. No identity header and no baggage are sent upstream.
- **Correlation.** On `/v1/route`, an inbound `X-Request-Id` is logged as
  `upstream_request_id` and the router returns its own `X-Request-Id`. On
  `/v1/messages`, the provider key's `forwarded_client_headers` are copied from
  the inbound request. An echoed `traceparent` is kept; the router's own tracing
  injects one only when none is present.
- **Loop protection** (`messages` only). The inner call carries `X-Weave-Router-Hop`, and an
  inbound gateway request carrying it is refused with
  `upstream_gateway_loop_detected`. Dispatch also refuses to send any routing
  model (`weave-*`) to an upstream provider, and a model alias cannot name one.
- **Terminal surfaces.** Routing markers, feedback links, `X-Router-*` response headers and `weave_cost` usage fields are hidden. The response `model` stays the concrete served model.
