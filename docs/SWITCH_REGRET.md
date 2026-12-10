Created: 2026-12-10
Last edited: 2026-12-10

# Replaying the switch rule against hindsight

`routingpolicy.DecideSwitch` holds a cheaper pick unless ten turns of savings
cover the cache rewrite. Whether ten is the right number depends on how long
sessions run and how often the classifier changes its pick, which unit tests
cannot answer. `cmd/replay-switch-regret` answers it from logs the router already
writes: it replays each session's `router.switch_shadow` lines under several
horizons and prices each result against the cheapest schedule that was possible.

```sh
go run ./cmd/replay-switch-regret -input /private/router-logs.jsonl \
  -downgrade-horizons 3,10,25 -upgrade-horizon 25
```

Try it on the authored sample at `cmd/replay-switch-regret/testdata/synthetic.jsonl`.
The sample shows the report's shape; its numbers say nothing about real traffic.

The input is the router's JSON log, or a log export that wraps each line in
`jsonPayload`. Lines for other events are ignored and counted. A
`router.switch_shadow` line without its time, session, pick or served model fails
the run. The command reads only model names, counts and timings, writes nothing
but the report, and never contacts a provider or a database.

## How a session is replayed

Each rule starts from the session's first logged model and then carries its own
state: the model it last served and the cache every earlier serve left behind.
Turn costs come from the same prediction `DecideSwitch` uses, so a rule is judged
by the prices it reasons with.

| Rule | What it serves |
|---|---|
| `served` | The models the router actually served. |
| `follow_pick` | The classifier's pick on every turn. |
| `horizon_D_U` | `DecideSwitch` with a downgrade horizon of D turns and an upgrade horizon of U. |

## How hindsight is computed

A turn's predicted cost depends on the model and on when that model last served,
not on the order of the other models. The solver therefore keeps the cheapest way
to reach each combination of last-served turns, and drops a partial schedule once
it cannot beat what the rule itself spent. The result is the exact minimum, checked
in tests against enumerating every schedule. When a session needs more
combinations than the solver's budget, it reports a proven lower bound instead and
counts the session in `hindsight_lower_bound_only_sessions`.

Hindsight may serve a turn only with a model the session had already seen, at or
above the lower of the pick's catalog tier and the tier the rule served. It never
saves money by serving worse than the rule did.

## Reading the report

- `regret_usd` is what the rule spent beyond hindsight. It is never negative.
- Compare `cost_usd` between rules only alongside `below_pick_turns`: a rule can
  look cheap by holding a lower-tier model the classifier wanted to leave.
- `worst_session` names the session that lost the most, as a place to start reading.
- Check `excluded` first. Parallel threads that share a session key cannot be told
  apart, so a session whose message count drops without a trim is left out. A large
  excluded share means the totals describe only part of the traffic.

The report prints its other limitations: predicted rather than billed costs, held-fixed
picks and timing, and turns that never reach the cost gate.
