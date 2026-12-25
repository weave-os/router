---
name: list-models
description: "List the models this Codex session can pin through the Weave Router."
---

<!-- weave-router managed list-models skill -->

# Weave Router forceable models

A bare `$list-models` is answered by the Weave Router itself: it replies with every
model `$force-model` accepts, grouped by provider, with `[x]` for models you can
force here and `[ ]` for refused ones, plus the shorthands (`opus`, `sol`, `luna`,
…) that resolve to each one. Below the list, one line per refusal cause gives a
count and what to do about it, and when causes are mixed each refused row also
names its cause. If the reply is already in the conversation, present it directly.

If you are reading this instead, the router did not answer the directive (an older
router, or the directive was not the whole message). Run:

```bash
(cd "$HOME" && WEAVE_SESSION_DIR="$OLDPWD" npx --prefix "$HOME" --ignore-scripts --package @weave-os/router@latest -y -- sh -c 'cd "$WEAVE_SESSION_DIR" && exec weave-router "$@"' weave-router models --codex{{SCOPE}})
```

and present the models it lists by exact id, grouped by provider. Models marked
`[ ]` there are excluded for this installation, so `$force-model` will not pin them
either; only `[x]` rows can be forced. That listing omits the shorthands.

Pin one with `$force-model <id or shorthand>`; add `:low`, `:medium`, `:high` or
`:max` to set reasoning effort, and `$unforce-model` returns to automatic routing.
