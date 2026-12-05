---
description: Route Claude Code through the Weave Router again (turn it back on).
allowed-tools: Bash(WEAVE_SESSION_DIR="$OLDPWD" npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router on:*)
---

Turn the Weave Router **on** for Claude Code by running:

`(cd "${HOME:?}" && WEAVE_SESSION_DIR="$OLDPWD" npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router on --claude{{SCOPE}})`

Then tell me to fully quit and reopen Claude Code so the change takes effect — it only reads the router setting at startup.
