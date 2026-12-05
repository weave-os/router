---
description: Show whether Claude Code is routing through the Weave Router or directly to Anthropic.
allowed-tools: Bash(WEAVE_SESSION_DIR="$OLDPWD" npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router status:*)
---

Report whether Claude Code is using the Weave Router by running:

`(cd "${HOME:?}" && WEAVE_SESSION_DIR="$OLDPWD" npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router status --claude{{SCOPE}})`

Then summarize the result for me in one line.
