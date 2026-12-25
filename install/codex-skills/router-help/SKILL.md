---
name: router-help
description: "Show how Weave Router works, available skills, and dashboard settings."
---

<!-- weave-router managed router-help skill -->

# Weave Router help

A bare `$router-help` is answered directly without a model turn (by the local
UserPromptSubmit hook or the Weave Router proxy).

Weave Router automatically picks the best model for each turn across your
connected subscriptions and providers.

Available skills:
- `$router-status` — check if routing is on/off and view session status
- `$router-on` / `$router-off` — turn Weave Router on or off (takes effect next launch)
- `$list-models` — list models you can pin
- `$force-model` (`$fm`) — pin this session to a model (optional `:low`/`:medium`/`:high`/`:max` effort)
- `$force-parent` — pin only this parent thread while subagents route automatically
- `$weave-subagents on|off` — follow the picker in this chat and route subagents automatically
- `$unforce-model` (`$ufm`) — clear an active pin and resume automatic routing
- `$router-feedback` (`$rf`) — rate or report a routing decision
- `$router-session` — show this session's ID
- `$router-help` — show this help summary

Manage subscriptions and org model settings at
https://app.weaveos.com/home/router/settings/subscriptions.
