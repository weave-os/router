Created: 2026-12-10
Last edited: 2026-12-10

# Replaying the switch rule against a seen-model benchmark

`routingpolicy.DecideSwitch` keeps the current model until a switch is worth the cache
rewrite. By default it moves to a cheaper pick once ten turns of savings cover the
rewrite, and to a more expensive one once 25 turns of the price difference do. A cold
cache, or a trim that breaks the cached prefix, lets it move at once, except that a
low-confidence upgrade always waits.

Whether ten is the right downgrade horizon depends on how long sessions run and how
often the classifier changes its pick, which unit tests cannot answer.
`cmd/replay-switch-regret` answers it from logs the router already writes: it replays
each session's `router.switch_shadow` lines under several horizons and prices each
result against a relaxed benchmark: the cheapest schedule in hindsight over the models
the session had already seen. The benchmark is computed per rule, so it is not one
shared target.

```sh
go run ./cmd/replay-switch-regret -input /private/router-logs.jsonl \
  -downgrade-horizons 3,10,25 -upgrade-horizon 25
```

Try it on the authored sample at `cmd/replay-switch-regret/testdata/synthetic.jsonl`.
The sample shows the report's shape; its numbers say nothing about real traffic.

The input is the router's JSON log, or a log export that wraps each line in
`jsonPayload`. Lines for other events are ignored and counted. A
`router.switch_shadow` line that is cut short, or has no time, session, pick or served
model, fails the run. A request that was routed twice, as when an escalation rolls back, logs
two lines with one request ID; the later line is replayed and the earlier one is
counted in `duplicate_requests`. The shadow lines carry no prompt or reply text. The
command writes nothing but the report and never contacts a provider or a database.

## How a session is replayed

Each rule starts from the first record's `current_model`, which is empty for a new
session, so turn 1 serves the pick. From there it carries its own state: the model it
last served and the cache every earlier serve left behind. Turn costs come from the
same prediction `DecideSwitch` uses, so a rule is judged by the prices it reasons with.

| Rule | What it serves |
|---|---|
| `cost_gate_selection` | The model recorded as `served_model` at the cost gate, before dispatch; this is not necessarily the model that ultimately served. |
| `follow_pick` | The classifier's pick on every turn. |
| `horizon_D_U` | `DecideSwitch` with a downgrade horizon of D turns and an upgrade horizon of U. |

A sibling rescue can replace the gate's choice after the line is written, and a failed
request never serves, so `cost_gate_selection` is the gate's decisions replayed as if each
one had served. For a baseline of what did serve, join the lines to successful
post-dispatch outcomes by request ID. This command does not do that join.

An export that starts mid-conversation records whether the first model's cache was cold
but not its age, so a warm one is priced as if it had just served. `DecideSwitch` does
the same when it has no cache record.

## How the benchmark is computed

A turn's predicted cost depends on the model and on when that model last served,
not on the order of the other models. The solver therefore keeps the cheapest way
to reach each combination of last-served turns, and drops a partial schedule once
it cannot beat what the rule itself spent. The result is the exact minimum, checked
in tests against enumerating every schedule. When a session needs more
combinations than the solver's budget, it reports a proven lower bound instead and
counts the session in `benchmark_lower_bound_only_sessions`.

The benchmark may use a model only once the session has seen it, at or above the lower
of the pick's catalog tier and the tier the rule served. When the pick is the lower of
the two, the benchmark can save by taking it.

It is relaxed because seeing a model earlier does not show it was still eligible. The
shadow line does not carry the eligible set, so the benchmark can use a model on a turn
where credentials, compatibility or availability would have excluded it. A replayed
horizon can hold an ineligible model for the same reason. Use regret to compare rules
on the same log, not as a saving that was available, and check eligibility before
choosing a production horizon from it.

## Reading the report

- `regret_usd` is what the rule spent beyond `seen_model_benchmark_usd`. It is never
  negative.
- Compare `cost_usd` between rules only alongside `below_pick_turns`: a rule can
  look cheap by holding a lower-tier model the classifier wanted to leave.
- `worst_session` points at the session with the most regret by `first_line`, its first
  line in the input file. The report carries no session, installation or request
  identifiers. Still keep reports from production logs private (for example, under
  ignored `.context/`), because they show traffic volume and spend.
- Check `excluded` first. Parallel threads that share a session key cannot be told
  apart, so a session whose message count drops without a trim is left out. Threads
  whose counts keep rising are not detected and are replayed as one session. A large
  excluded share means the totals describe only part of the traffic.

The report prints its other limitations: predicted rather than billed costs, held-fixed
picks and timing, and turns that never reach the cost gate.
