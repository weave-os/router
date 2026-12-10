# @weave-os/router

One command to set up Weave Router for Claude Code, Codex, OpenCode, pi, omp, or GitHub Copilot.

The package was renamed from `@workweave/router`. The old package remains
published as a compatibility alias and continues to receive the same releases;
it prints a migration warning directing users to `@weave-os/router`.

```bash
npx @weave-os/router                       # open the hosted setup page
npx @weave-os/router --claude              # install for Claude Code
npx @weave-os/router --codex               # install for the OpenAI Codex CLI
npx @weave-os/router setup --claude --codex # configure both native clients
npx @weave-os/router accounts list --claude # list enrolled subscription accounts
npx @weave-os/router login claude           # enroll Claude with a one-year login (PKCE)
npx @weave-os/router login codex            # choose a Codex access token or ChatGPT sign-in
npx @weave-os/router login codex token      # use a Business/Enterprise Codex access token (hosted: opens Weave)
npx @weave-os/router status                 # connectivity, native configs, account health
npx @weave-os/router --opencode            # install for opencode
npx @weave-os/router --pi                  # install for pi + Loom UI
npx @weave-os/router --omp                 # install for omp (oh-my-pi); needs omp on PATH
npx @weave-os/router --copilot            # install for GitHub Copilot CLI
npx @weave-os/router --copilot --vscode   # add Weave Router to VS Code Copilot Chat
npx @weave-os/router --copilot --app      # add Weave Router to the GitHub Copilot app (quit the app first)
npx @weave-os/router --scope project       # per-repo install; key-bearing config stays out of git
npx @weave-os/router --local               # self-hosted via docker-compose (localhost:8080)
npx @weave-os/router --base-url https://router.acme.internal
npx @weave-os/router --email you@example.com # set identity without prompting
npx @weave-os/router --claude --return-url https://app.example.com/onboarding # continue after a verified install
npx @weave-os/router --non-interactive     # reads $WEAVE_ROUTER_KEY, no prompts (defaults to claude)
```

In local VS Code Copilot Chat, open **Chat: Manage Language Models** after setup.
On the **Weave Router** group, choose **Update API Key**, enter your Router key,
then select **Weave Router** in the chat model picker. VS Code stores the key.
See the [VS Code setup guide](https://github.com/weave-os/router/blob/main/install/README.md#github-copilot-chat-in-vs-code-using-npm)
for custom profiles and self-hosted Routers.

For Claude Code the installed statusline and `/force-model`, `/router-*` slash
commands also refresh themselves in the background about once a week (never
overwriting a wrapper you edited). Opt out with `WEAVE_STATUSLINE_UPDATE=0`, or
just the commands with `WEAVE_COMMANDS_UPDATE=0`. Codex installs native `$` skills
plus managed `SessionStart`/`Stop` hooks: the latest routed model is reflected in
the terminal title and a compact `Weave Router · …` status message is shown when
the router reports a new route. Existing Codex hooks are preserved. OpenCode and pi
have their own target-specific integrations.

Version-pin for reproducible setups:

```bash
npx @weave-os/router@0.1.0 --claude --scope project
```

Switch on/off without uninstalling (keeps your config so switching back is
instant; requires an explicit client):

```bash
npx @weave-os/router off --claude      # route Claude Code directly to Anthropic
npx @weave-os/router on --claude       # route Claude Code through the router again
npx @weave-os/router status --codex    # is Codex on the router or direct?
```

Claude Code reads its router setting at launch, so quit and reopen it after an
on/off. Codex and opencode pick it up on their next run. Inside Claude Code the
slash commands `/router-off`, `/router-on`, and `/router-status` do the same.
Codex installs `$router-status`, `$router-off`, `$router-on`, and
`$router-models` skills that call the same CLI verbs, plus a
`$disable-routing` skill that switches its next session back
to the normal provider; Codex does not support third-party `/disable-routing`
slash commands. The shell equivalent is `npx @weave-os/router disable-routing`.
Cursor has no config file we own — toggle its base URL override in **Settings →
Models** instead, with a custom model named `Weave Auto`.

Pick which models the router is allowed to route to:

```bash
npx @weave-os/router models --claude                  # list every model, with its on/off state
npx @weave-os/router models --codex                   # same, for a Codex install
npx @weave-os/router models disable gpt-5.6 --claude  # take one out of rotation
npx @weave-os/router models enable gpt-5.6 --claude   # put it back
```

Inside Claude Code that's `/router-models` (alias `/models`). Editing needs a
router that serves the model-selection API; against the Weave-hosted router the
list still prints and points you at the dashboard, where model selection is an
organization-wide setting.

Uninstall:

```bash
npx @weave-os/router --uninstall                       # Claude Code, user scope
npx @weave-os/router --uninstall --codex               # Codex, user scope
npx @weave-os/router --uninstall --opencode            # opencode, user scope
npx @weave-os/router --uninstall --pi                  # pi, user scope
npx @weave-os/router --uninstall --omp                 # omp, user scope (also removes the omp plugin)
npx @weave-os/router --uninstall --scope project       # Claude Code, inside the repo
npx @weave-os/router --uninstall --codex --scope project
```

## What it does

On macOS and Linux, this package runs [`install.sh`](../install.sh). On
Windows, it uses the full Bash installer when Git Bash is available and
otherwise falls back to a native Node.js installer, so a fresh Windows machine
does not need Git Bash, WSL, or jq for basic setup. The no-Bash path configures
the client's router connection and supports uninstall for Claude Code, Codex,
OpenCode, pi, and omp. It does not yet install shell-based status displays, hooks, or
slash-command assets; commands such as `status`, `update`, `models`,
subscription login, and account management still require Git Bash or WSL.

Five install targets:

- **Claude Code** (default) — patches `~/.claude/settings.json` (or
  `<repo>/.claude/settings.json` with `--scope project`) so `claude` routes
  through Weave automatically. Anthropic plan credentials flow through to
  api.anthropic.com.
- **Codex** (`--codex`) — patches `~/.codex/config.toml` (or
  `<repo>/.codex/config.toml`) with a managed `[model_providers.weave]`
  block plus `model_provider = "weave"`. Fresh installs select `weave-auto`,
  while reinstalling preserves an existing model choice. The provider preserves
  the active ChatGPT OAuth login. No install pins `X-Weave-Router-Strategy`;
  every endpoint keeps its router's configured default. Switching models with
  Codex's native `/model` picker mid-session forces the named model and its
  selected reasoning effort; the model a session launches with stays a
  baseline that routes automatically, and selecting **Weave Router** resumes
  per-request routing. An existing `$fm`
  session pin still applies in automatic mode until `$ufm` clears it. Re-run
  `npx @weave-os/router --codex` and restart Codex to enable this on an older
  install. `gpt-5.6-sol`, `gpt-5.6-terra`, `gpt-5.6-luna`, and `gpt-6-sol`
  can use the active ChatGPT plan; other selected models use their WorkWeave
  deployment or BYOK credential.
  Re-running the installer refreshes the Weave provider, and `--uninstall --codex`
   removes it while preserving the other settings in your config. Codex does not load
   third-party slash-command files; the installer provides native skills
   `$force-model` (`$fm`), `$unforce-model` (`$ufm`), and `$router-feedback`
   (`$rf`), whose invocations are handled by the router directly. It also
   installs `$router-status`, `$router-off`, `$router-on`, and `$router-models`,
   which call this installer's own verbs, plus a `$disable-routing` skill that
   returns the next Codex session to the default provider without logging out
   or deleting the router configuration. The managed lifecycle hooks also keep
   the latest routed model in the terminal title and emit a compact status
   message when the router reports a new route.
- **opencode** (`--opencode`) — merges a Responses-format `provider.weave`
  entry backed by `@ai-sdk/openai` into
  `~/.config/opencode/opencode.json` (or `<repo>/opencode.json` with
  `--scope project`). OpenCode major version 2 is required when the CLI is
  installed and available on `PATH`. Installation activates `weave/auto` and
  parks any prior default model so `off` and uninstall can restore it exactly.
  The installer uses OpenCode's native Responses provider and session headers;
  no plugin is installed. Re-install rewrites only the managed provider and
  removes any stale v1 plugin registration/files while preserving unrelated
  providers, MCP servers, agents, and plugins.
- **pi** (`--pi`) — registers the `weave` provider and installs this package as
  a pi extension. Stock pi then gets the Loom startup header, Wooly's animated
  mascot, the persistent actual-route display, cumulative session savings,
  `/fm` + `/ufm` model-pin commands with a `[forced]` status, and the
  context-isolated `dispatch` tool. There is no forked pi binary and no separate
  Loom runtime.
- **omp** (`--omp`) — installs this package as an omp plugin with
  `omp plugin install`, writes the router key and endpoint to
  `~/.omp/agent/` (`<repo>/.omp/agent/` with `--scope project`), and sets
  omp's `modelRoles.default` to `weave/auto`, keeping your other roles and
  saving the default it replaces. If omp's `modelRoles` can't be read or isn't
  a record, it is left unchanged with a warning; pick `weave/auto` with
  `/model` in omp then. `omp` must be on `PATH`; the no-Bash Windows path looks
  for `omp.exe` from omp's own installer (an npm `omp.cmd` shim is not
  detected). The plugin is global to omp, so project scope only scopes the
  key, endpoint and default model; launch omp there with
  `PI_CODING_AGENT_DIR=<repo>/.omp/agent omp` (PowerShell:
  `$env:PI_CODING_AGENT_DIR="<repo>\.omp\agent"; omp`). Project and `--dir`
  installs refuse to run when git tracks `.omp/agent/.weave_router_key`,
  `.omp/agent/weave-router.json` or `.omp/agent/config.yml`, or can't tell
  whether it does. `off`,
  `on` and `status` are not supported for omp. With `omp` on `PATH`,
  `--uninstall --omp` drops `weave/` model roles and restores the saved
  default, removes the key and endpoint files and, in user scope, the plugin;
  if omp can't update its roles, nothing is removed. Without `omp` on `PATH` it
  removes only the key and endpoint files and warns that the roles (and, in
  user scope, the plugin) are left for `omp` to clean up. Files git tracks are
  never removed.

See the [main installer docs](https://github.com/weave-os/router/tree/main/install)
for the full reference.

## License

Apache-2.0 starting with version `0.2.24` of both `@weave-os/router` and
`@workweave/router`. See the bundled `LICENSE` and `NOTICE` files.
Earlier published versions retain their original licenses. Third-party peer
dependencies are separately licensed and are not bundled in this package.

## Requirements

- Node ≥ 18 (ships with `npx`)
- Windows users can run the command from PowerShell with Node.js/npm installed;
  Git Bash/WSL is optional for basic setup
- macOS/Linux users need Bash on PATH
- `jq` is reused when available; otherwise, on macOS (arm64/x86_64), Linux (arm64/x86_64), and Windows Git Bash (x86_64), the installer downloads checksum-verified jq 1.8.1 to `~/.weave/bin`. Other architectures need jq installed manually. No Homebrew or administrator access is needed. Downloads require access to GitHub.

## Why npx

`npx @weave-os/router` provides one-command setup and painless version
pinning.

## Older npm

On npm ≤ 6 the bundled `npx` treats an undeclared `-y` as consuming the next
token, so `npx -y @weave-os/router --claude` silently drops the package name
and resolves the following argument as the command instead. Either upgrade
(`npm i -g npm@latest`) or name the binary explicitly:

```bash
npx --package @weave-os/router -y -- weave-router --claude
```

That form is correct on every npm version.
