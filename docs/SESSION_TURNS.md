# Session turns

`GET /v1/sessions/{session_id}/turns` returns each turn of one client session
with the model the router chose and why. Use it to answer "why did this turn go
to that model?" from a terminal, a script or a client command.

## Authentication

Authentication, installation scoping and the rate limit are the same as the
[session cost](SESSION_COST.md) endpoint: send an active routing key (`rk_`) or
analytics key (`ra_`). The lookup never spans installations, and the endpoint
shares that route group's installation rate limit.

```bash
curl -sS -H "Authorization: Bearer $WEAVE_ROUTER_KEY" \
  "$WEAVE_ROUTER_URL/v1/sessions/$SESSION_ID/turns" | jq .
```

In Claude Code, the session id is `$CLAUDE_CODE_SESSION_ID` (`/router-session`
prints it).

## Response

```json
{
  "session_id": "0f5c…",
  "turn_count": 2,
  "truncated": false,
  "turns": [
    {
      "timestamp": "2026-12-10T17:00:00Z",
      "request_id": "req-1",
      "turn_type": "main_loop",
      "requested_model": "claude-opus",
      "decision_model": "deepseek-v4-flash",
      "decision_provider": "openrouter",
      "decision_reason": "cluster_argmax",
      "classifier_label": "simple",
      "classifier_probabilities": {"simple": 0.7, "hard": 0.3},
      "candidate_scores": {"deepseek-v4-flash": 0.82, "glm-5.1": 0.79},
      "sticky_hit": false,
      "input_tokens": 1200,
      "output_tokens": 300,
      "actual_cost_usd_micros": 2500,
      "actual_cost_usd": 0.0025,
      "requested_cost_usd_micros": 40000,
      "requested_cost_usd": 0.04,
      "total_latency_ms": 850
    }
  ]
}
```

Turns are the session's turn-serving (`router.upstream`) spans, oldest first.
At most 500 are returned; `truncated` is `true` when the session has more.

| Field | Meaning |
| --- | --- |
| `decision_model`, `decision_provider` | The model and provider that served the turn. |
| `decision_reason` | The router's recorded reason for the choice. |
| `classifier_label` | The class the policy classifier predicted, when the strategy uses one. |
| `classifier_probabilities` | The classifier's probability per class, when recorded. |
| `candidate_scores` | The score of each candidate model the policy considered, when recorded. |
| `fallback_reason` | Why the router fell back from its first choice, when it did. |
| `sticky_hit` | Whether the turn reused the session's pinned model. |
| `*_usd_micros` | Authoritative cost integers, as in [session cost](SESSION_COST.md). |

Optional fields are omitted when the turn has no value for them.

## Errors

Error bodies and authentication failures follow [session cost](SESSION_COST.md#errors).

| Status | When |
| --- | --- |
| `400` | The session id is empty or longer than 128 bytes. |
| `401` | The key is missing, unknown, revoked, or is neither a routing nor an analytics key. |
| `404` | No turns for this session in the key's installation, or the session is in a blind experiment. |
| `429` | The installation's rate limit is exhausted. |
| `503` | This deployment has no telemetry storage, or key verification is temporarily unavailable. |
| `500` | Unexpected failure. |

Blind-experiment sessions read as not found, matching session cost, so the
endpoint never reveals an experiment arm.
