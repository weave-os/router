<div align="center">
<img width="7559" height="1200" alt="Weave Router" src="docs/router-banner.png" />

[![License: Apache-2.0](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)
[![Managed deployment](https://img.shields.io/badge/dynamic/json?url=https%3A%2F%2Frouter.weaveos.com%2Fv1%2Fversion&query=%24.display&label=managed%20deployment&color=EC6341&cacheSeconds=1800)](https://github.com/weave-os/router/deployments)

![Built with Weave Router](docs/badges/router-badge-dark.svg)
</div>

# Weave Router

Weave Router is a proxy that selects a model for each API request. It works with
Anthropic, OpenAI, and Gemini APIs, so you can use it with coding tools or your
own application. You can use the hosted router or run it yourself with your own
provider keys. For the best experience, use the managed router hosted by Weave.

> [!TIP]
> Want to use the router to get the most out of open source models for $10/month? Try [Weave Max](https://weavemax.com), first month free!

The router uses an HMM classifier policy to choose from enabled models.
It supports streaming, tool calls, and vision.

## Get started

For the hosted router, run the installer and follow the setup prompts:

```bash
npx @weave-os/router
```

You'll need Node 18 or later. The hosted setup page can help you get a router
key; you can also create one in the [Weave dashboard](https://app.weaveos.com/)
under Settings → API keys. To choose a tool directly, use one of these commands:

```bash
npx @weave-os/router --claude
npx @weave-os/router --codex
npx @weave-os/router --copilot
npx @weave-os/router --opencode
npx @weave-os/router --pi
```

The installer configures your selected tool to use Weave. For Copilot, it adds
Weave Router to the model picker; you can also start it with
`copilot --model weave/auto`.

For example, to switch Codex back to its previous provider, run
`npx @weave-os/router off --codex`. Use `on --codex` to switch back to Weave,
or `--uninstall --codex` to remove the configuration. See the [installation guide](install/README.md) for
what changes for each tool, project-level setup, and all available options.

For client-specific setup, connection checks, switching back, and uninstall, see the
[Router quickstart](https://weaveos.com/router/quickstart), [Claude Code guide](https://weaveos.com/router/claude-code),
and [Codex CLI guide](https://weaveos.com/router/codex).

### GitHub Actions

Use the router in a shared workflow with a repository or organization secret
named `WEAVE_ROUTER_KEY`. For example, this workflow turns published release
notes into a short support-team brief in the Actions run summary:

```yaml
name: Release brief
on:
  release:
    types: [published]
permissions: {}
jobs:
  summarize:
    runs-on: ubuntu-latest
    steps:
      - uses: weave-os/router@main # Pin to a reviewed commit for production.
        id: brief
        with:
          router-key: ${{ secrets.WEAVE_ROUTER_KEY }}
          prompt: |
            Write three bullets for the support team covering customer-visible
            changes in these release notes. Use only the information provided.

            ${{ github.event.release.body }}
      - name: Show brief
        env:
          BRIEF: ${{ steps.brief.outputs.response }}
        run: printf '%s\n' "$BRIEF" >> "$GITHUB_STEP_SUMMARY"
```

Each invocation sends the supplied prompt to Weave Auto. For a self-hosted
router, set `base-url` to its API base URL ending in `/v1`.

### FreeHand (bring your own harness)

Set `WEAVE_ROUTER_API_KEY` to a Weave Router routing key (`rk_…`) and use
FreeHand's OpenAI Responses provider. No separate FreeHand login is required.

```bash
freehand --provider openai-responses \
  --api-base https://router.weaveos.com/v1 \
  --api-key-env WEAVE_ROUTER_API_KEY \
  --model weave-auto
```

For self-hosted setups, use your router's URL ending in `/v1`. FreeHand can
run shell commands without confirmation; use a sandbox with no unrelated
credentials for untrusted workspaces or prompts.

## Run it yourself

You'll need Docker, Go 1.26 or later, a provider API key, and a local checkout.
For example, with an OpenRouter key:

```bash
git clone https://github.com/weave-os/router.git
cd router
echo 'OPENROUTER_API_KEY=sk-or-v1-...' >> .env.local
echo 'ROUTER_ADMIN_PASSWORD=replace-with-a-strong-password' >> .env.local
make full-setup
```

This starts the router and Postgres, creates a router key, and offers to set up
Claude Code. The router listens at <http://localhost:8080> and the dashboard is
at <http://localhost:8080/ui/>. The router key (`rk_...`) is printed during
setup; use it to authenticate clients. Your provider key is separate and stays in
`.env.local`. Without an admin password, inference still works but dashboard
administration is disabled.

> [!NOTE]
> `make full-setup` runs the local-development stack from the root
> `docker-compose.yml`, with a stub classifier and fixed credentials. Use it to
> try the router on your machine; don't deploy it. To run the router in
> production on your own host, see the
> [self-hosted production guide](docs/SELF_HOSTED.md).

To connect another supported tool to the local router, add `--local` to its
installer command, for example:

```bash
npx @weave-os/router --codex --local
```

Cursor routes its Agent and Ask chats through the router. Cursor calls the base
URL from its own servers, not from your machine, so a `localhost` router is
unreachable: use the hosted router or a publicly reachable self-hosted URL. In
Cursor, open Settings → Models, turn on *OpenAI API Key* with your `rk_...`
router key, set *Override OpenAI Base URL* to `<base-url>/v1`, and add a custom
model named `Weave Auto` (the router also accepts `weave-auto` and rejects other
`weave-` names). Tab
completion and Apply stay on Cursor's own models, and BYOK needs a paid Cursor
seat.

The self-hosted router sends prompts to your configured provider. It also
supports OpenTelemetry for tracing. For configuration, deployment details, and
other provider options, see the [configuration reference](docs/CONFIGURATION.md).

### Self-hosted HMM

The optional self-hosted HMM is a barebones, frozen version of the policy. It
doesn't include the managed service's training, online learning, or registry.
For the best experience, use the [Weave-managed router](#get-started). The
self-hosted stack defaults to it (`hmm_embedding`). The local compose stack
boots on a local-dev-only stub classifier (`smoke/hmmstub`) that puts every
turn in one routing group; `make up-hmm` (also local dev only) swaps in the
real sidecar. See the
[HMM guide](sidecars/hmm/README.md) for setup.

### Architecture

The local development stack includes the router, classifier, and Postgres.
Docker Compose uses a stub classifier by default. `make up-hmm` switches to
the optional frozen HMM sidecar on port `8093`, which uses a compatible
embedding service (Google's embedding API by default). For production
deployments, see the [self-hosting guide](docs/SELF_HOSTED.md).

```mermaid
flowchart LR
    accTitle: Weave Router local development stack
    client["Claude Code · Codex<br/>opencode · pi · Cursor<br/>Your own app"]
    router["Router :8080<br/>/v1/messages<br/>/v1/chat/completions<br/>/v1/responses<br/>/v1beta/models/:action<br/>POST /v1/route<br/>(decision only)<br/>Dashboard /ui"]
    hmm["Classifier<br/>Stub by default<br/>Optional frozen HMM"]
    pg[("Postgres<br/>installations, rk_ keys,<br/>encrypted BYOK keys, usage")]
    providers["Model providers<br/>Anthropic · OpenAI · Gemini<br/>OpenRouter and any<br/>OpenAI-compatible endpoint"]
    otel["Your OTLP collector<br/>Honeycomb, Datadog, Grafana"]

    client -->|"Request<br/>rk_… bearer token"| router
    router -->|"Response<br/>(streamed when requested)"| client
    router -->|"classify request"| hmm
    router -->|"auth, config, usage"| pg
    router -->|"provider key from env or BYOK"| providers
    router -.->|"spans and usage logs"| otel

    classDef external fill:#f4f4f5,stroke:#a1a1aa,color:#3f3f46
    class providers,otel external
```

Multi-replica deployments also need Pub/Sub for cache invalidation; Docker
Compose runs an emulator locally.

## API

The router accepts Anthropic Messages (`/v1/messages`), OpenAI Chat Completions
(`/v1/chat/completions`), OpenAI Responses (`/v1/responses`), and Gemini requests
(`/v1beta/models/:action`). To inspect a routing decision without sending a
request to a model, use
`POST /v1/route`. The [endpoint reference](docs/ENDPOINTS.md) covers health
checks, response costs, and the other endpoints.

For example, using the local router:

```bash
curl http://localhost:8080/v1/chat/completions \
  -H 'Authorization: Bearer rk_...' \
  -H 'Content-Type: application/json' \
  -d '{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Hi"}]}'
```

See the [configuration reference](docs/CONFIGURATION.md) for router settings,
the [analytics guide](docs/ANALYTICS_EXPORT.md) for exporting routing decisions,
and the [session cost guide](docs/SESSION_COST.md) for usage and savings.

For the rest of the documentation, including routing terminology and policy
integration, see the [documentation index](docs/README.md).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for development setup and tests. The
[architecture guide](AGENTS.md) describes the package layout and the
[benchmark guide](bench/README.md) covers the evaluation harness.

## License

[Apache License 2.0](LICENSE). See [NOTICE](NOTICE) and
[THIRD_PARTY.md](THIRD_PARTY.md) for attribution and third-party licenses.
The Apache-2.0 release line begins with `router-v0.2.24`; earlier releases
retain the licenses they shipped with.
