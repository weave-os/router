# HMM deterministic selection in Go

Architecture of the HMM strategy's deterministic layer — roster ownership and
within-cluster arm selection — which lives in the Go router. The sidecar keeps
ML inference (complexity classification) only.

The staged rollout (`ROUTER_HMM_SELECTION_SHADOW` → `ROUTER_HMM_GO_SELECTION`)
is complete and both flags are gone: Go selection is the only path. The
classifier contract followed: the classifier (`policy_router_v5`,
`/v5/classify`) returns classifier facts and never names an arm.

## Why

The roster↔catalog binding (`internal/router/hmm/mapping.go`,
`internal/router/hmm/roster.go`) historically dropped unknown roster IDs
silently. One inert roster arm caused a production incident: 19.8% of
balanced-cluster turns fell through to maximum-tier arms ($821 of $1,022
cluster spend). Moving the roster to declarative data that Go validates
fail-loud, and the deterministic selection walk into Go, removes that failure
class and shrinks the sidecar's authority to what only it can do: ML inference.

## Target state

| Concern | Owner |
|---|---|
| Roster contents (`hmm_router_cluster_roster_v7` JSON) | Declarative data, loaded and fail-loud validated by Go at boot (`internal/router/rosterdata`) |
| Roster↔catalog validation | Go: `hmm.ValidateRosterIDs` (`internal/router/hmm/validate.go`) plus the `validate-roster` CLI for CI |
| Within-cluster deterministic arm selection (harness policy, preference-adjusted WII/WPI ranking, ranked cluster-fallback walk) | Go: `internal/router/hmm/selection` |
| Complexity classification (ML) | Python classifier (`policy_router_v5` contract): `predicted_label`, `class_order`, `class_probabilities` and the classifier identity |
| Ranked cluster fallback (per-group probability, roster arms, eligible arms) | Go: `internal/router/hmm/selection`, from the classifier's class probabilities and the admitted roster |

## Configuration

Managed gateway admission loads the conversation's immutable selection from the
serving registry, validates it in Go, and supplies a request-bound roster. Selection
v3 shares one code candidate per internal/stable target and assigns default/customer
rosters as configuration. Existing conversations retain their admitted roster; new
conversations receive promotions or roster rollback. See
[SERVING_CONTROL.md](SERVING_CONTROL.md#shared-code-cohorts-and-roster-configuration-selection-v3)
for schema, retention and reader-rollout requirements.

Rosters come from the admitted serving selection, not a boot file. The local
compose stack serves the same runtime from the stub's read-only serving
registry directory (`ROUTER_SERVING_REGISTRY_URI` set to a local path). The
legacy `ROUTER_POLICY_ENVIRONMENT` lane-head reader remains, local-dev only, for
`make up-hmm` until a public v5 classifier package exists; managed boot refuses it. With no serving target or release, HMM strategies return HTTP 503.

Per decision: Go's deterministic pick serves (reason suffixed `:go_selection`)
and the sidecar's classifier label/confidence is kept. Explicit force-cluster
and per-key cluster overrides take precedence when they actually constrain the
pick (a ranked-group pass-through with no configured list for the winning group
does not).

The organization quality/price dial is applied only after the classifier band,
candidate set, sidecar allowlist, and harness membership are fixed. Within that
eligible pool, v7 rosters score each arm as `alpha*WII - (1-alpha)*WPI`.
The user-facing neutral value (`0.70`) maps to the independently tuned alpha for
each band; an unset or exactly neutral preference uses the generated fixed order
and score map byte-for-byte. Manual pins and harness vendor priority remain
stronger tiers than the dynamic score, and original roster position breaks ties.

The same Go scorer produces `/v1/router/routing-distribution` and the per-arm
scores used by effort hysteresis. WPI is a normalized evaluation-workload axis,
not a billing rate; preview dollars always come from catalog serving prices.

Selection is **fail-closed**. A classifier response that is not classifier facts
(for example a `policy_router_v1` decision), or a ranked fallback holding
no eligible arm, is rejected as a classifier outage and the turn returns HTTP
503. There is no classifier-picked arm to fall back to: the response carries no
model, provider or roster ID.

See [CONFIGURATION.md](CONFIGURATION.md) for the full variable reference.

## Deployment and rollback

Managed serving pins the classifier release in the selection set, so router
code and classifier promote and roll back independently
([SERVING_CONTROL.md](SERVING_CONTROL.md#classifier-service-selection-v4-candidate-v3-classifier-api-v5)).
Every `/v5/classify` response must echo the pinned release and artifact; a
mismatch fails the turn closed. There is no runtime flag to flip.

Without managed admission, roll back roster content by republishing the previous
policy release; an invalid release fails boot. Managed
serving instead promotes the prior immutable policy reference on the current code
binding, preserving existing conversations without rebuilding or creating a
customer-specific revision.

## Offline model-agreement candidate

`internal/router/switchpolicy` is an experimental replacement for the competing
ordinary upgrade/downgrade gates. It is consumed by `cmd/replay-switch-policy`
and the opt-in internal shadow comparison described below. Neither consumer
controls dispatch. Existing serving gates and organization overrides remain
unchanged; authoritative adoption and override migration are separate work.

The candidate uses one minimum qualifying probability and consecutive votes for
the exact provider, model, and quality group. Higher-group changes use the
upgrade requirement; lower-group and lateral changes use the downgrade
requirement. The requirements count qualifying observations, not independent
statistical evidence. A different destination, disqualifying probability,
ineligible proposal, or incumbent confirmation resets the run. Changing the
configuration also resets pending votes. Ordinary same-model labels do not
rewrite the incumbent's accepted group or change reasoning effort.

Cache warmth and history trimming cannot authorize a switch. Explicit manual,
incumbent-ineligible, recovery, and active-quality-floor reasons are the only
overrides. The caller must establish compatibility, funding, and recovery
eligibility before supplying an override; a floor cannot lower an already higher
quality group. This evaluator does not decide when a stream may be retried.

Every decision carries its base state revision. `Commit` checks against a latest
in-memory value for offline replay and sequence tests. A future database adapter
must enforce the comparison atomically in its update; reading a row and then
calling this function does not provide concurrency protection.

The replay command accepts content-free JSONL, for example:

```json
{"id":"synthetic-1","session_key":"synthetic-thread","role":"default","timestamp":"2026-01-01T00:00:00Z","proposal":{"target":{"provider":"openai","model":"gpt-6.1-sol"},"group":"high"},"confidence":0.9,"eligible":true,"observed":{"provider":"openai","model":"gpt-6.1-sol"}}
```

```sh
go run ./cmd/replay-switch-policy -input /private/proposals.jsonl \
  -upgrade-votes 3 -downgrade-votes 5 -minimum-confidence 0.5 \
  -trace /private/new-replay-trace.jsonl
```

Three-up/five-down is a comparison default, not an approved fleet calibration.
The input must supply canonical quality groups, eligible candidate identities,
and known overrides. Unknown fields are rejected to catch accidental inclusion
of conversation content. Observations must be unique and ordered by timestamp
within each full pin key and role. Traces are private files created without
overwriting; the summary includes the input hash and coverage counts.

Every pin bucket starts with empty state: no incumbent, pending votes, or prior
revision is loaded. Its first eligible proposal becomes the initial model
immediately, without waiting for the upgrade/downgrade vote count. Continuation
analysis therefore requires history from pin creation. A mid-session suffix is
treated as a new bucket, not as a continuation of the existing model; its choices
and transition counts can differ. An explicit starting-state input is not
supported, and every emitted summary discloses this cold-start boundary.

The command serializes state and holds proposals and request timing fixed. It
does not generate alternative model outputs, reclassify future requests, replay
distributed database scheduling, or estimate quality, billing, or latency.
Prepare the proposal stream from classifier/ranker evidence and explicitly
account for excluded or unsupported branches; do not silently remove individual
requests from a vote sequence.

## Internal agreement shadow

The organization-only integer `agreement_shadow_epoch` defaults to 0 (off). A
fresh positive value starts a run; use a new value when resuming after disabling
and never reuse an old epoch. The epoch is part of the durable state key, so old
votes and late callbacks cannot enter a newly activated run. The setting
is honored only for admitted `prod/weave-internal` requests with a complete
release/binding/state namespace. Stable and self-hosted requests ignore it. It
compares fixed 1-up/5-down and 2-up/5-down policies, both at confidence 0.50,
without changing any serving decision or making a classifier/provider call.
Merging or deploying this code does not enable the experiment.

The proposal is reconstructed from the returned classifier's raw group and
effective arm order, intersected with the request's eligible roster IDs. Canonical
effort suffixes are stripped for membership, and the actual request-resolved
provider is used.
Missing, overridden, or inconsistent selection evidence produces a gap instead
of a guessed candidate. No prompt or response content enters shadow state or logs.

Each full admission-scoped pin key and role has a separate row in
`router.agreement_shadow_states`; the 1-up and 2-up histories are distinct values
committed atomically together with a compare-and-swap revision. They never read
or write each other's votes, and the table is separate from live session pins.
An initial segment starts from the eligible live incumbent when its quality
group is known; otherwise it cold-starts and records that initialization. A
changed classifier/selection identity starts a new segment. The shadow identity
normalizes the primary `hmm` and `hmm_embedding` adapter labels; matching classifier,
selection-policy and roster fingerprints preserve votes across those labels.
Explicit beta/Qwen strategies remain distinct. A hypothetical
incumbent absent from the current eligible targets is replaced immediately with
the typed incumbent-ineligible exception.

Processing runs asynchronously after terminal response telemetry, which gives
the actual served model and failover outcome. Transport failures/rescues, manual/compaction
interventions, unavailable classification evidence, and unsupported paths break
the segment. Request-start timestamps detect out-of-order completions across
workers: these invalidate the old segment rather than manufacturing consecutive
votes. Such overlaps can reduce comparison coverage substantially. Shadow-store
errors log diagnostics and never change a response or prevent baseline telemetry
from being attempted. Idle state is removed by the hourly sweep after seven days.

Completed HTTP 200 turns retain their classifier evidence even when telemetry
labels their output `max_tokens`, refusal, or invalid tool arguments. Those quality
labels remain on the comparison log; they are not transport failures. Successful
force/unforce commands record an unsupported-turn boundary for the affected
thread's pin roles after pin persistence and before acknowledgement, under a
shared two-second best-effort budget. This prevents an immediate tool-result
continuation from joining pre-command votes. Shadow errors do not reject the
command, and failed or rejected commands do not record a successful boundary.

Activation is a separate operational action: apply the table migration before
deploying the binary, then explicitly select a fresh positive epoch for an internal installation
through the existing admin flag controls. No operational change is performed by
this PR. Monitor `router.agreement_shadow` and `router.agreement_shadow.gap` logs,
joined by request ID to ordinary telemetry. Comparison rows include both policy
parameters, proposed/selected identities, votes, direction, reason, simulated
switch, source policy/release identities, segment and initialization metadata.

Before comparing switch counts, reconcile opted-in baseline requests with
comparison/gap/error events. Exclude invalidated segments and any stream with
dropped observations or shadow-update errors; do not silently splice the remaining
rows. Report coverage by turn type, installation and overlap, model usage, and
qualified upgrade holds. Missing or intervention segments are not evidence that
recovery or forcing has been counterfactually validated. The shadow holds live
classifier evidence and tool history fixed, so it still does not measure alternative
answer quality, cache behavior, billing, or the result of a fleet-wide rollout.

## Ordinal tail probability shadow

The cost gate compares the classifier's single most likely band
(`DecisionConfidence`, i.e. `ChosenScore = max_c p(c)`) against a confidence
threshold, treating `{low, medium, high, maximum}` as unordered classes. That
hides how much probability mass sits above or below the pinned band. On a
`medium` pin with `low 0.05, medium 0.25, high 0.45, maximum 0.25`, there is a
`0.70` chance the turn needs a tier above `medium`, yet `max p = 0.45 < 0.50`
holds the upgrade. Symmetrically, on a `high` pin with
`low 0.30, medium 0.45, high 0.20, maximum 0.05`, `medium` suffices with
probability `0.75`, yet `max p = 0.45 < 0.50` holds the downgrade.

Under asymmetric ordinal loss (`L_under` for serving below the needed band,
`L_over` for serving above it) and an amortized switch cost `E_switch / H`, the
Bayes rule depends on cumulative tail mass rather than `max p`: upgrade when
`P(Y > k) >= (L_over + E_switch/H) / (L_over + L_under)`, and downgrade when the
symmetric lower-tail bound clears. Postgres request telemetry now persists that
sufficient statistic on `router.model_router_request_telemetry.ordinal_tail_shadow`
(`jsonb`, `NULL` when uncomputed): `upper_tail_prob = P(Y > pin_band)` on every
computable turn, including same-model stays that capture hidden upper-tail stays;
`candidate_lower_tail_prob = P(Y <= candidate_band)` only when the candidate band
sits strictly below the pin; the band labels `pin_policy_group`,
`candidate_policy_group`, `classifier_predicted_label`; and
`classifier_candidate_group_mismatch`. That flag fires whenever both
`classifier_predicted_label` and `candidate_policy_group` normalize to known
bands and differ (`classifier_predicted_label != candidate_policy_group`); if
either label is missing or unrecognized, the flag stays `false`. A roster fallback is
one cause: the unreachable argmax band is inspected instead of the band actually
selected. An organization override that rewrites the candidate band after
classification is another, since `ChosenScore` still reads the pre-override
argmax. Recording the candidate lower tail beside the mismatch flag exposes that
gap in both cases.

### Calibration and taxonomy caveats

Softmax calibration for the classifier is unverified in serving, and
`P(Y > k) >= max_c p(c)` holds automatically whenever the argmax band ranks
strictly above the pin band, so on those turns a same-threshold boolean would
confound targeting quality with raw switch volume. The shadow logs continuous
tail probabilities (never threshold-baked
booleans at `0.50`), which lets an operator evaluate a rate-matched threshold
`t*` at constant switch volume before touching any policy. Legacy `"explore"`
normalizes to `low` for compatibility (matching `hmm.isToolExecutionResult`),
though it historically marked a tool-execution phase rather than pure difficulty;
`"fast"` also maps to `low` and `"balanced"` to `medium`. Unknown labels fail
closed (`ordinal_tail_shadow IS NULL`), as do probabilities that are non-finite,
negative, above one, sum away from the simplex by more than `1e-5`, or carry an
unrecognized label key. Nothing is silently dropped.

### Isolation boundary

These fields are computed inside `internal/routingpolicy` (`serveCostGate`) and
persisted only to `router.model_router_request_telemetry.ordinal_tail_shadow`.
No serving path reads them, so removing the computation changes only that
telemetry column. Every existing `router.switch_shadow` key and value is unchanged.

### Experiment hygiene

- **Owner:** Router HMM selection / routing-policy maintainers.
- **Evaluation and promotion:** collect at least 7 days of
  `router.model_router_request_telemetry` rows with
  `ordinal_tail_shadow IS NOT NULL` and `turn_type = 'main_loop'`. Check
  cumulative-tail calibration against `router.router_feedback.suggested_label`,
  compute the rate-matched quantile threshold `t*` that matches live
  upgrade/downgrade volume, and compare downstream outcomes on the discordant
  turns where live `max p` gating and rate-matched tail gating disagree: escalation
  floor firing within `N = 5` turns; `router.router_feedback.suggested_label`
  above the served band (`source IN ('user', 'auto')`); downgrade then re-upgrade
  churn within the session; and net billed session cost after the turn. Promote
  ordinal tail gating to serving in a separate PR only if it improves quality and
  churn on the discordant turns without raising billed session cost.
- **Removal:** remove these shadow fields once ordinal tail gating is promoted to
  serving, or rejected after the 7-day evaluation window.

### Evaluation procedure

Measure the live switch rate from the served decision relative to the incumbent
(the model the turn would have stayed on), not from `would_switch`/`would_reason`,
which describe the shadow gate's own verdict rather than what serving did. Hold
the other gate conditions fixed so the comparison isolates the tail statistic.
Within each eligible cohort (for example by `pin_tier`, `turn_type = 'main_loop'`,
and `ordinal_tail_shadow IS NOT NULL`), set separate upgrade and downgrade rate-matched
thresholds `t*`: the tail-probability value whose upgrade (or downgrade) rate
matches the live volume in that cohort, so tail gating reproduces observed switch
volume before any policy change. Report any residual tie mismatch when a cohort
cannot be matched exactly, since equal tail probabilities can straddle the live
rate.

Then compare both disagreement directions (tail gate upgrades where live max-p
held, and tail gate holds where live max-p upgraded) against request-linked
`router.router_feedback.suggested_label` above the served band
(`source IN ('user', 'auto')`) and downstream session outcomes
(escalation-floor firing within `N = 5` turns, downgrade-then-re-upgrade churn
within the session, and net billed session cost after the turn).

