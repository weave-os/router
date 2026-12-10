---
name: router-status
description: "Show whether Codex uses Weave Router and summarize its latest recorded route."
---

<!-- weave-router managed router-status skill -->

# Weave Router status

When the user invokes `$router-status`, report whether this Codex installation
routes through the Weave Router.

Run exactly:

```bash
(cd "$HOME" && WEAVE_SESSION_DIR="$OLDPWD" WEAVE_CODEX_STATUS_SESSION="${CODEX_SESSION_ID:-}" npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router status --codex --explain{{SCOPE}})
```

Report the routing state and any details for the active session returned by the command. Do not change any configuration.
