# Run Freehand through the Weave Router

Freehand runs on macOS, Linux, or WSL2. With Python 3.10+ in a virtual environment, install it with `pip install freehand-ai` ([upstream quick start](https://github.com/microsoft/FreeHand#quick-start)). You don't need a Freehand login for this setup.

1. Get a routing key (`rk_`) from the [Weave dashboard](https://app.weaveos.com/), or follow the [self-hosted setup](../README.md#run-it-yourself) and run `make full-setup` to seed a local key. Self-hosted inference needs a provider credential on the router, e.g. an OpenRouter key in the router's ignored `.env.local`. Freehand only needs the routing key.
2. Have your secret manager export `WEAVE_ROUTER_KEY` in the shell that starts Freehand. Keep the value out of configuration files, shell history and logs.
3. Merge these fields into your user settings at `~/.freehand/config.json`. Save any previous values so you can restore them later. The shell policy keeps key, secret and token variables out of Freehand's tool subprocesses.

   ```json
   {
     "gateway": {
       "api_base": "https://router.weaveos.com/v1",
       "api_key_env": "WEAVE_ROUTER_KEY"
     },
     "model": "weave-auto",
     "prompt_cache_key": true,
     "shell_environment_policy": {"ignore_default_excludes": false}
   }
   ```

For a local router use `http://localhost:8080/v1`. The CLI sends HTTP from the machine running Freehand; in a container or on a remote host, use a router address reachable from there. Start a **new** session with `freehand` in your project directory. To switch back, restore your previous settings (remove the added fields if previously absent) and start another new session.

Freehand's [gateway](https://github.com/microsoft/FreeHand/blob/50ffa8842478ff61982d1b2b543fe8486412566c/docs/gateway.md#L3-L15) selects `openai-responses` for `weave-auto`. The [provider](https://github.com/microsoft/FreeHand/blob/50ffa8842478ff61982d1b2b543fe8486412566c/src/freehand/runtime/providers.py#L304-L352) appends `/responses` and sends the key as a bearer token. The gateway has no custom-header setting. For Chat and Responses the router reads `X-Weave-Router-Key`, then the bearer, then `x-api-key`; a Messages integration needs the custom `X-Weave-Router-Key` header to keep router and upstream auth separate. A client provider key is bound to its surface and never funds or displaces a BYOK gateway.

Use `weave-auto` explicitly: a concrete model name is still routed, and an unknown `weave-` name returns HTTP 400 (`unknown_routing_model`). Leave `X-Weave-Model-Passthrough` unset.

## Verify a session

Use the same router host and routing key throughout. The examples below use the local router; for hosted use `https://router.weaveos.com`.

1. Check authentication and routing without inference. No provider key is needed for this request:

   ```bash
   WEAVE_ROUTER_URL=http://localhost:8080
   curl -sS "$WEAVE_ROUTER_URL/v1/route" \
     -H "X-Weave-Router-Key: $WEAVE_ROUTER_KEY" \
     -H 'Content-Type: application/json' \
     -d '{"model":"weave-auto","messages":[{"role":"user","content":"Say hello."}]}'
   ```

   Expect a routing decision. This endpoint evaluates a Messages-shaped request; it does not predict the model that will serve the Responses turn. If a classifier-thread token is attached, the check returns HTTP 409 (`classifier_requires_inference_endpoint`); retry without that token.

2. In an empty working directory, run a small tool call (this step uses inference):

   ```bash
   freehand -p 'Use the bash tool to run pwd and tell me the directory.' --json
   ```

   Look for a `tool_end` event for `bash` and a successful final result. Copy the **path** from the initial `session` event. Its display ID is different from the UUID Freehand sends to the router. With the default session affinity enabled above, read the wire UUID from the session metadata:

   ```bash
   read -r -p 'Freehand session path: ' session_dir
   SESSION_ID=$(python3 -c 'import json,sys,uuid; print(uuid.UUID(json.load(open(sys.argv[1]))["session_id"]))' "$session_dir/.state/meta.json")
   ```

3. Check [session cost](SESSION_COST.md) after the turn completes:

   ```bash
   curl -fsS -H "Authorization: Bearer $WEAVE_ROUTER_KEY" \
     "$WEAVE_ROUTER_URL/v1/sessions/$SESSION_ID/cost"
   ```

   Expect `request_count >= 1`. Compare `actual_cost_usd` (models used) and `requested_cost_usd` (requested-model baseline). The endpoint accepts a routing or analytics key (`rk_` or `ra_`) from the same installation via bearer or `X-API-Key`. If telemetry hasn't committed yet, retry briefly; for a persistent 404 check the UUID and that your ingress preserves Freehand's `session_id` and User-Agent headers.
