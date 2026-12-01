# Upstream gateway service mode

An enterprise AI gateway can call the router server-to-server. Developers keep
authenticating to their gateway as they do today. When one picks a routing
model such as `weave-auto` in Claude Code, the gateway asks the router which
concrete model and effort to use, then serves the turn itself.

```text
Claude Code ──▶ upstream gateway ──(OIDC ID token, POST /v1/route, weave-auto)──▶ router
                     ▲                                                            │
                     └────────────── { model, effort, provider, reason } ─────────┘
```

This decision-only surface is the default. An issuer can also be allowed on
`/v1/messages`, where the router serves the turn and calls back into the
gateway through the installation's provider keys (for example
`auth_type=wif`); see `surfaces` in
[CONFIGURATION.md](CONFIGURATION.md#upstream-gateway-service-mode).

Configuration is in [CONFIGURATION.md](CONFIGURATION.md#upstream-gateway-service-mode).

## Inbound authentication

The gateway signs a short-lived JWT as its own OIDC issuer. The router accepts
it when:

- `iss` matches a configured `issuer_url` exactly;
- the signature verifies against a key from that issuer's discovery document
  (`jwks_uri`), using an allowed asymmetric algorithm and a `kid`;
- `aud` contains the configured audience and `sub` is an allowed subject;
- `exp` and `iat` are present and `exp - iat` is within `max_lifetime`.

Key retrieval sits behind the `auth.OIDCKeySet` port (`internal/oidcjwks`
implements it), so another inbound method can plug in without touching the
middleware. Keys are refreshed every 10 minutes, and at once (at most once a
minute) for an unknown `kid`. If a refresh fails, keys the issuer last served
keep verifying for up to 24 hours; an unknown `kid`, older keys, or a
discovery document naming another issuer fail closed.

The issuer entry names an existing session issuer (`session_issuer_kid`). That
binds the gateway to one installation: its routing policy, allowed models,
provider keys, spend caps and billing apply, and revoking the issuer turns the
gateway off.

Gateway mode follows the bound issuer, not the token format. A delegated
session token (`rs_`) signed by a session issuer that a configured gateway is
bound to gets every protection below, and its `sub` is the session. `rs_`
tokens from other issuers and ordinary router keys (`rk_`) never enter this
mode.

## Request handling

- **Surface.** The issuer's `surfaces` decide where the credential is
  accepted. `route` (the default) is `POST /v1/route`. `messages` is
  `POST /v1/messages` and `POST /v1/messages/count_tokens` (Claude Code counts
  tokens before a turn; the router answers it with a local estimate and never
  calls upstream). Anything else returns `upstream_gateway_surface_rejected`.
- **Decision.** `/v1/route` takes the Anthropic Messages body the client sent
  and returns only `model`, an `effort` (omitted when there is none) and a
  `thinking` object. The router makes no upstream call, and the prompt is used
  only to route. Routing models such as `weave-auto-efficient` and
  `weave-auto-beta` (on the beta host) are selected by the request's `model`,
  with the same admission rules as other clients. `thinking` is present only
  when the request turned thinking off on an adaptive-thinking model: it is the
  model's off mode (`between_tools` or `disabled`, with effort capped at
  `high`), or it is omitted, with effort `low`, for models that only think
  adaptively. Restrict the installation's `AllowedModels` to the models the
  gateway can serve.
- **Errors.** Every error on the route, including admission refusals, is
  `{"error":{"code","message"}}`, plus `beta_url` on
  `421 misdirected_serving_channel`. Routing failures are `503 no_decision`,
  so the caller falls back to its default model. An organization with the
  `route_decision_format` flag override set to `full` gets the previous
  response (`model`, `effort`, `provider`, `reason`) and Anthropic errors,
  except for refusals written before its flag overrides load (an invalid key,
  a gateway surface or hop refusal), which always use the compact envelope.
- **Credential isolation.** After verification the router removes
  `Authorization`, `x-api-key` and the router-key header from the request, so
  the inbound token can never be copied onto an upstream call.
- **Session.** An `rs_` token's signed `sub` is the session and keys pins.
  For an OIDC token the session ID comes from the configured `session_headers`,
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
