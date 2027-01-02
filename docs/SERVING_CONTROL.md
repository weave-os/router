# Managed serving controller contract

The `policyctl serving` group is the low-level interface for a trusted deployment
workflow. It does not build images, deploy Cloud Run services, change revision tags,
grant IAM access, or turn on managed serving. Those preparation steps belong
to the environment's orchestrator. The remaining top-level policy commands
(`compile`, `check-rosters`) only build and check policy artifacts; the lane-head
`validate`, `publish`, `promote`, `rollback`, `status` and `export` commands are removed.

The trust model is a single operator team publishing through one workflow identity.
The registry therefore keeps the guarantees that prevent state corruption (immutable
content-addressed objects, generation CAS on target state, strict decode, live
destination validation) and drops the layers that only defended against a hostile
registry writer. The kept list is at the end of this document.

## Command surface

`policyctl serving` exposes five verbs. The four control-plane verbs accept
`--registry gs://<bucket>/<prefix>` (default `gs://weave_ml/weave_registry`);
the managed serving registry is `gs://weave_ml/weave_registry/router/serving`.
`export-selfhosted` defaults `--registry` to that serving registry.

```bash
policyctl serving publish  --kind candidate|selection_set|proposal --manifest <file> [--dry-run]
policyctl serving publish-release --candidate <file> --selection-set <file> --proposal <file> [--dry-run]
policyctl serving apply    --proposal <ObjectRef.json> | --proposal-sha256 <sha256> [--dry-run]
policyctl serving status   --target staging|prod/stable|prod/weave-internal | --proposal <ObjectRef.json>
policyctl serving export-selfhosted --target prod/stable [--activation <id>] [--registry <root>] [--previous <running export>] --out <dir>
                           --router-image-digest sha256:<64 hex> [--rebind-router-digest] --classifier-url http://classifier:8080 [--classifier-image-digest sha256:<64 hex>]
                           [--worker-project selfhosted] [--worker-region local] [--worker-revision selfhosted-router]
```

| Command | Required inputs | Effect | Stdout on success |
| --- | --- | --- | --- |
| `serving publish` | `--kind`, `--manifest` | Strict-decodes the file (`DisallowUnknownFields`, no trailing JSON), runs the kind's `Validate`, and publishes the bytes immutably at `artifacts/<sha256>.json` with a `DoesNotExist` precondition plus read-back verification. Never activates anything. | `ObjectRef` — `{"uri","sha256","generation"}` |
| `serving publish --dry-run` | `--kind`, `--manifest` | Every pre-write check a publish performs (artifact kind, strict decode, `Validate`, supported schema) and reports the digest the bytes would publish under. Opens no registry connection and writes nothing. Any JSON encoding of the manifest is accepted — there is no canonical-byte requirement; surrounding whitespace is trimmed before digesting, exactly as `publish` stores it. | `{"kind","sha256"}` |
| `serving publish-release` | `--candidate`, `--selection-set`, `--proposal` | The three `serving publish` calls of one release in one invocation: publishes candidate → selection set → proposal through the same create-only path, binding each manifest to the reference — including the registry-assigned generation — of the object published before it. Never activates anything. | `{"candidate","selection_set","proposal"}`, each an `ObjectRef` |
| `serving publish-release --dry-run` | Same | Every pre-write check on all three manifests, with the references filled in at a placeholder generation, and reports the candidate's digest. Opens no registry connection and writes nothing. | `{"candidate":{"kind","sha256"},"selection_set":{"kind","validated"},"proposal":{"kind","validated"}}` |
| `serving apply` | `--proposal <ObjectRef.json>` **or** `--proposal-sha256 <digest>` | Reads the proposal at its exact generation, checks `sha256(stored bytes) == ref.sha256`, computes the activation transition against the authoritative target state (replay detection first), validates the proposal (evidence, candidate attestation, every lane against its live worker and classifier revision, scope rules), then CASes the target's single state object, superseding the outgoing activation and applying explicit withdrawals in the same write. A proposal with `scope: rollback` — or any proposal listing `withdraw_activations` — additionally has its `source_candidate` checked against the target's retained activation history before the CAS, on the dry run as well as the commit. | `ActivationResult` — `{"snapshot":{"state","generation"},"activation","outcome":"activated"\|"superseded","replayed"}` |
| `serving apply --dry-run` | Same | Everything above except the CAS: no registry write, no infrastructure change. A proposal that was already activated reconciles to its original outcome instead of re-validating destinations, so completed retries never require healthy old revisions. | `PreparationResult` — `{"proposal","prepared",` `"activation"?}`; `prepared:true` means ready to apply, `prepared:false` with `activation` means already applied |
| `serving status --target` | `--target` | Authoritative target state read (`state/<env>/<target>.json`, falling back to the legacy path for targets that have not applied since the layout move). Never validates against reachable workers. | `ServingStateSnapshot` — `{"state","generation"}` |
| `serving export-selfhosted` | `--target`, `--out`, `--router-image-digest`, `--classifier-url` (`--rebind-router-digest`, `--classifier-image-digest` and `--previous` optional) | Read-only against the source registry. Copies one activation's (default: current) candidate, classifier release and policies into an empty directory, applies only explicitly requested image rebinds, writes a fresh selection set, serving state and classifier runtime binding bound to a self-hosted worker, and reads the result back through the directory store and `PrepareWorker` before printing. See [Self-hosted export](#self-hosted-export). | `{"router","router_env","classifier","classifier_env","source"}` |
| `serving status --proposal` | `--proposal <ObjectRef.json>` | Outcome reconciliation for that exact proposal: scans the target's activations for `activation.proposal == ref`. | `ActivationResult` with `replayed:true` if activated; otherwise `{"proposal","activated":false,"generation"}` |

Removed verbs `validate`, `resolve`, `prepare`, `activate`, and `rollback` exit
non-zero with a message naming the replacement (`publish --dry-run`,
`apply --proposal-sha256`, `apply --dry-run`, `apply`, and
`apply --proposal <ref>` with a proposal whose scope is `rollback`). Each verb
defines only the flags listed above; any other flag — including the retired `--approved-proposal`, `--workflow-actor`,
`--validation-origin`, and `--stored` — is a usage error before the registry is
opened. Approval is the protected environment the command runs in, the execution
identity recorded on the activation is derived from the environment
(`GITHUB_ACTOR@run:GITHUB_RUN_ID`, else `USER`, else the proposal's `actor`), and
destination validation calls the HTTPS origins the selection set's lanes declare.

### Exit codes and output conventions

- Exit `0`: the command succeeded and stdout holds exactly one indented JSON
  document of the shape listed above. Nothing else is written to stdout.
- Exit `1`: any failure. The error is printed to stderr as plain text and also as a
  structured `slog` JSON record (`"msg":"Serving command failed"`). Stdout stays empty,
  so callers may parse stdout unconditionally when the exit code is `0`.
- A concurrent writer, a `previous_selection_set` that no longer matches the incumbent,
  or a moved target generation fail with an error wrapping `policyregistry.ErrConflict`
  (message contains `conflict`). Compose a fresh proposal against the current state.
- `apply` may fail **after** the CAS committed if stdout delivery fails. The
  error then starts with `activated; output observation degraded`. Do not create a new
  proposal: run `status --proposal` (or re-run `apply` with the same proposal) to
  reconcile the outcome without creating another activation.

### Roster commands

- `policyctl check-rosters` prints a JSON report with `compiled`, `skipped` and
  `failed` rosters. A roster in a source schema the compiler does not accept is a
  historical artifact and is skipped, not failed. A reviewed v7 roster the compiler
  rejects fails: that drift would strand production without a publishable policy.
  Every compiled roster must also pass the catalog validation `publish` applies,
  because a policy that fails it can never become a release.
- The lane-head verbs `validate`, `publish`, `promote`, `rollback`, `status` and
  `export` are removed; `policyctl serving` publishes and inspects v5 serving releases,
  and `serving export-selfhosted` replaces the lane-head `export`.
- The retired serving verbs `validate`, `resolve`, `prepare` and `activate` exit
  non-zero and name the `publish`/`apply` invocation that replaced them.
- `serving publish` digests the manifest bytes exactly as they would be stored;
  `--dry-run` performs every pre-write check and reports that digest without opening
  the registry. `serving apply --dry-run` stops after destination validation.
- Every applied or replayed activation can change retained binding eligibility, so
  `serving apply` publishes an admission invalidation for the target each time. A
  failed publish is logged and workers fall back to cache TTL expiry.

## Registry layout

```
<root>/artifacts/<sha256>.json               immutable manifests (candidate, selection_set, proposal)
<root>/state/<env>/<target>.json             mutable, generation-CAS'd control state, one per target
<root>/router_serving/v1/<kind>/sha256/<sha256>.json     v1 manifests — read-only history
<root>/runtime_state/router_serving/v1/targets/<env>/<target>/state.json   v1 state — read-only history
```

`<env>` is `staging` or `prod`; `<target>` is `staging`, `prod/stable`,
`prod/weave-internal`, or `prod/beta`. `prod/beta` is a production cohort on the
beta channel: admission there needs the installation's beta channel permission, and
like stable it enables only the `primary` classifier variant.

Objects under `artifacts/` are content-addressed by the digest of the exact bytes
published; the object's `schema_version` selects the decoder, and `artifacts/` holds
v2 schemas plus the opt-in v3 selection schema described below. Objects under the legacy `router_serving/v1/...` namespaces decode
forever as v1 objects, because the activation history inside every state object
references them and content-addressed objects can never be rewritten without orphaning
those references. Each v2 kind is a read-side family that also admits the v1 object it
folds (`candidate` ⊇ `releases`, `selection_set` ⊇ `selection_sets`, `proposal` ⊇
`proposals`), so a v2 proposal may name a v1 `previous_selection_set` — the incumbent binding is
exact whatever layout the incumbent was published under — and
`apply --proposal-sha256` resolves `artifacts/` first, then the legacy namespace.
The `selection_set` a new activation would serve is floored: a proposal naming a set
outside `artifacts/` is rejected before the CAS with an error wrapping
`policyregistry.ErrSelectionSetLayoutFloor`, on every activation path including
rollback. Historical v1 activations stay readable, admissible and withdrawable; only
the set a target would newly serve must be v2. New writes go only
to `artifacts/`: a publish with a v1 kind (`releases`, `classifiers` → `candidate`;
`bindings`, `profiles`, `selection_sets` → `selection_set`; `proposals` → `proposal`)
is rejected before the registry opens, naming the kind it folded into.

Target state moves lazily: readers try `state/<env>/<target>.json` first and fall back
to the legacy `runtime_state/...` object. The first `apply` on a target under this
layout reads whichever exists and CASes the new path with a `DoesNotExist`
precondition; the incumbent binding comes from the proposal's `previous_selection_set`,
so no generation is transcribed between paths. Nothing needs manual migration, and the
state-path move is independent of the selection-set floor: a target still on the legacy
state path bootstraps onto `state/<env>/<target>.json` on its next apply, but that apply
must name an `artifacts/` selection set. In-flight proposals whose `selection_set` is
v1 no longer apply — republish the set as a v2 `selection_set` and compose a new
proposal over it.

### Fleet-rollout gate

Every worker admission reader and `policyctl serving` reader must understand the
schema being activated and the `state/` path before activation. Gate v3
support specifically before the first v3 activation. Bootstrap
validates immutable references; cache misses also resolve authoritative target
state. An old binary that keeps writing the legacy
state path after a new-path object exists splits the control plane, and an old binary
cannot decode a target whose current selection set is v2, so its admissions fail
closed. Gate the first apply per target on image rollout, not on merge. After the
first v2 apply on a target, reverting the binary is a one-way door for that target;
the designed object-level rollback is a `scope: rollback` proposal, not a code revert.

`scripts/serving_admission_check` is not part of this gate and not part of the fleet.
It is a loopback-only integration harness: it requires a loopback host in
`ROUTER_TEST_DATABASE_URL` and enforces nothing else about the database, so use a
disposable local Postgres fixture. It leaves no residue: on success and on failure it
deletes the installation it created (whose cascades carry the keys, subject access,
profile assignment, session bindings and request attribution) plus the credential
subject those cascades leave behind, then re-counts those tables and fails if any
fixture row survived. It exercises
`internal/postgres/serving.NewServingAdmissionRepo(...).Admit` — credential-subject
enrollment and rotation fences, concurrent first-admission collapse onto one binding,
profile assignment, and the database admission clock — against a fixture decision
closure. It opens no registry, reads no serving state, and
therefore proves nothing about registry layout, v2 decoding, or a deployed
revision's readiness.

## Manifest kinds

Three immutable kinds are published; every field is required unless marked optional.
The v2 shapes below remain supported; [selection v3](#shared-code-cohorts-and-roster-configuration-selection-v3) separates code from policy configuration.
The exported Go contracts in `internal/policyregistry/` define the exact JSON. Digests
are `sha256` hex of the stored bytes; `ObjectRef` is `{uri, sha256, generation}` and
must point inside the registry root.

**`candidate`** (`schema_version: router_serving_candidate_v2`) — one per build, shared
across targets. Merges the v1 release and classifier bundle: `router_image_digest`,
`selection_policy` (`PolicyObject` into `router_policy/v1/policies/sha256/...`),
`classifier` (identity, `package`, `auxiliary_models` — explicit even when `{}` —
and `configuration`), `requirements` (`runtime_contract`, `policy_schema`,
`classifier_wire_schema`, `taxonomy_sha256`), and `provenance` (`router_revision`,
`weave_revision`, `build_attestation`).

The optional `strategy_policies` map pins an independent compiled policy for a
beta classifier variant. Each key must identify a pinned classifier variant;
the policy must share its schema and ordered taxonomy. Routing and model discovery
use that policy only for the requested strategy, preserving the default policy.

Clients can select an automatic router with the request `model` IDs
`weave-auto`, `weave-hmm-20261019-0001v1`, `weave-hmm-beta`,
`weave-qwen-20261008-0001v2`, and `weave-decision-model-20261019-0001v1`.
`weave-auto` uses the configured default. `weave-hmm-20261019-0001v1` always
selects the release's primary HMM classifier, which every managed release
serves. The other IDs select the corresponding classifier variant and its pinned
roster within the admitted release; when the admitted release (or, for the
decision model, the worker) no longer provides a variant, the request is served
by the primary HMM classifier of the same admitted release instead. The worker
never changes the admitted release. Managed variant selection requires internal
organization admission without a subscriber plan. Classifier variants use the
existing classifier sidecar.

`GET /v1/router/models?scope=selection` lists these IDs and upstream model IDs
with a description and a `kind` of `router` or `direct`. These IDs are the only
way to select an alternate router: the in-session `/beta` and `/beta-llm`
commands are retired, a `/beta` typed now is an ordinary prompt, and stored
session beta preferences are no longer read.
Signed atomic-classifier thread enrollment remains authoritative for `weave-auto`;
selecting an alternate router requires a fresh thread.

**`selection_set`** (`schema_version: router_serving_selection_set_v2`) — one per
target per change: `target`, `default` lane, `profiles` (map of profile key → lane;
explicit even when `{}`). A **lane** is `candidate` (`ObjectRef`), `project`, `region`, `router` and
`classifier` (`RevisionBinding`: `name`, `url`, `audience`, `image_digest`,
`configuration`), `attestation` (`ObjectRef` to physical-revision evidence), and for
profile lanes `profile_key`, `profile_policy`, `profile_requirements`. Deployment
bindings and routing profiles embed inline; the candidate ref is what "same composition
across targets" and rollback-source checks compare by identity.

**`proposal`** (`schema_version: router_serving_proposal_v2`) — one per target per
change: `target`, `previous_selection_set` (optional; omitted only when bootstrapping a
target), `selection_set`, `source_candidate`, `scope`
(`full|router|roster|classifier|profile|custom|rollback`), `profile_key` (profile scope
only), `actor`, `reason`, `request_id` (any non-empty string ≤ 128 chars, e.g.
`run_id:lane_index`), `created_at`, `evidence[]`, `withdraw_activations[]` (explicit
even when `[]`). There is no `expected_generation`: `previous_selection_set` binds the
incumbent's content, the CAS binds its generation.

**Control state** keeps its v1 shape (`router_serving_control_state_v1`): `target`,
`current_activation_id`, `sequence`, `activations` keyed by activation UUID. Each
activation records `selection_set`, `proposal`, `request_id`, `actor`,
`workflow_actor`, `activated_at`, and optional `superseded_at`, `withdrawn_at`,
`replacement_id`. `previous_selection_set` and the recorded history may reference v1
selection sets; `selection_set` may not. An exact rollback must therefore name a
previously activated set that is itself stored under `artifacts/`: rolling back to a
set a target only ever served as a v1 object fails closed on the layout floor.
Republishing that composition under `artifacts/` does **not** make it rollbackable —
the republished object is a new reference the target never activated, so exact
rollback rejects it too. A target whose only good history is v1 recovers by rolling
forward onto a v2 selection set carrying that composition, which restores routing but
cannot remove profile keys registered since (forward scopes preserve the registered
profile inventory). Every target gets one v2 activation and regains exact rollback
from then on.

Evidence and attestation objects (`build_attestation`, lane `attestation`,
`evidence[]`) are arbitrary `gs://` objects inside the registry, verified at apply
time by exact generation and digest.

## Workflow contract

A change costs **three publishes**: the candidate once per build (shared by every
target), then a selection set and a proposal per target. Evidence and attestation
objects are published by the deployment control plane as before.

1. `publish --kind candidate --dry-run` in CI, then `publish --kind candidate` once the
   image is built. The `ObjectRef` output is the lane input for every target.
2. Deploy the revisions, publish revision evidence, then
   `publish --kind selection_set` and `publish --kind proposal` for the target.
   `publish-release --candidate <file> --selection-set <file> --proposal <file>` does
   steps 1 and 2 in one invocation once all three manifests are composed, filling the
   candidate and selection-set references in as it goes.
3. `apply --dry-run --proposal <ref>` for a no-write preview, then `apply` from the
   protected environment. Retry `apply` with the same proposal if the outcome is
   ambiguous; it replays the original activation instead of creating a second one.
4. `status --target` after activation, or `status --proposal` to reconcile one run.
5. To roll back, publish a proposal naming the `artifacts/` selection set the target
   previously served, its `source_candidate`, the current incumbent as
   `previous_selection_set`, and `scope: rollback`; then apply it like any other
   proposal:

   ```bash
   policyctl serving apply --dry-run --proposal rollback-proposal.json
   policyctl serving apply --proposal rollback-proposal.json
   ```

Profile registration and version changes use a `profile`-scoped proposal. Forward
scopes preserve registered profile keys and revisions. An exact whole-selection
rollback uses `scope: rollback` through `apply` — the verb no longer distinguishes
rollbacks, the proposal's scope does, and `apply` runs rollback-source validation for
it; only that scope can restore
the historical profile inventory, including removing profiles introduced later or
restoring older profile revisions. All lanes still require artifact and live readiness
validation, and the same CAS applies. A fresh request for a profile absent from the
restored set fails closed instead of falling back to the default. Historical manifests
and revisions remain retention roots and are not deleted.

Same `request_id` with the same proposal returns the original activation (`replayed:
true`) even after supersession or a worker outage; it never makes it current again. A
second proposal that reuses a `request_id` is simply a second activation — the id is
an audit field, reconciliation keys on the proposal ref. A new promotion of identical
candidate bytes intentionally creates a new activation incarnation without resetting
older supersession deadlines.

### `publish-release`

An `ObjectRef` carries the generation the registry assigns when the object is created,
which nobody can know for an object that does not exist yet. `publish-release`
therefore **fills in** the references it creates rather than asking the caller to
transcribe them: after the candidate is published, every selection-set lane that names
the candidate — by digest, or by leaving the reference blank — is bound to its exact
reference, and after the selection set is published the proposal's `selection_set` and
`source_candidate` are bound the same way. A lane pinned to a different,
already-published candidate keeps it; a selection set that names the candidate nowhere,
or a proposal that names a different `sha256`, belongs to another release and is
rejected before the manifest that names it is written. The candidate file itself is
published byte-for-byte as written.

The generation is the only field filled in silently. A reference the caller did write
is strict-decoded like any manifest field — a misspelled or mistyped field is an error,
not something the fill discards — and a `uri` or `sha256` naming an object other than
the one being published fails closed instead of being overwritten.

Filling is deterministic — the filled manifest is re-encoded from the same document
with the same references — so re-running a release derives the same bytes, and the
create-only path of `publish` reports the objects that already exist with their
existing references and no new write, whether they were published by an earlier full
run or by a run that failed part-way through. `publish-release` never reads or writes
target state and never applies, activates or withdraws anything; `apply` remains a
separate, approved step.

`--dry-run` runs every check the release performs, filling the references with a
placeholder generation, and reports only the candidate's digest: the selection set's
and the proposal's digests depend on references that do not exist until the candidate
and the selection set are published.

Manifests whose references are still to be filled are read as generic JSON documents
with numbers kept as their literal text, so a generation is never rounded through
`float64`; only the filled bytes are strict-decoded as a manifest.

## Non-circular configuration and evidence

Configuration artifacts cover effective behavior-affecting settings and exact
secret-version references, including transport endpoints/audiences and timeout
settings. They exclude only bootstrap back-references such as a selection-set
reference and evidence references. Do not exclude behavior-affecting transport
configuration merely to make composition easier. Bootstrap references are
validated separately as exact immutable inputs, not treated as behavior config.

Create physical-revision evidence from the deployment control plane before
private readiness: exact revision, resolved OCI image identity, effective
configuration, secret versions, target and environment. This is what a lane's
`attestation` references; it must not reference the containing lane, selection
set, or later successful smoke. Publish the selection set next, then perform
private readiness/smoke against those identities and publish the proposal's
evidence. This order avoids configuration→selection-set→lane→configuration and
lane→post-readiness-evidence→lane digest cycles.

The controller verifies that every proposal evidence artifact, the source candidate's
build attestation, and every lane attestation exists at its exact GCS generation and
matches its digest (audit payloads are bounded to 8 MiB). This is byte integrity,
not an invented proof format or signature verifier. Evidence semantics/provenance
are trusted assertions by authorized registry writers, independently supplemented
by actual destination validation. Environment integration must authorize those
writers, verify real image/configuration state, and bind later smoke/evaluation
evidence to the exact tuples tested. Derived customer or component-only tuples do
not inherit a source whole-release evaluation claim; their own fresh destination
validation is mandatory.

Approval is enforced by the orchestrator's protected environment and restricted
registry-writer identity. The workflow that passes that gate chose the proposal
digest; the activation records the execution identity derived from that
environment separately from the operator frozen in the proposal's `actor`. Neither
identity should come from untrusted request text.

## Private destination validation

Validation runs from an authorized environment-local runner that can reach both
private revisions. `apply` calls each lane's declared worker and classifier `url` with
an identity token minted for the lane's `audience`. There is no HTTP, redirect,
public-readiness, or control-plane-only bypass. Requests have a two-minute
end-to-end deadline so zero-traffic revisions can cold-start, and responses have a
1 MiB bound. Google identity tokens travel in `X-Serverless-Authorization`,
preserving the normal routing/subscription `Authorization` header.

The worker implements `POST /internal/serving/validate`, only in private managed
serving mode. It accepts `WorkerValidationRequest` (target, optional profile key,
exact selection), loads that snapshot, verifies local boot identity and its own
catalog, and returns `WorkerAttestation`. It does not admit a conversation, invoke
an inference provider, bill a request, poll a mutable head, or check unrelated
targets. The internal service token restricts this endpoint to approved validation
principals even when worker ingress permits load balancer requests.

The classifier must implement `GET /internal/serving/attestation`, returning
`ClassifierAttestation`: readiness, exact revision, complete core identity,
loaded package reference, explicit auxiliary-model inventory (including `{}`),
and loaded behavior-affecting configuration reference. Identity must describe
verified loaded content, not merely echo expected environment variables. All
references must match the proposed candidate, including storage generations.

Destination attestations are memoized for the duration of one activation and are
keyed by the complete `RevisionBinding` they were obtained from (name, url,
audience, image digest, configuration reference), so the lanes of one proposal that
share a classifier revision attest it once instead of once per lane. Worker
attestations additionally key on the full `WorkerValidationRequest` (target,
profile key, exact selection), because `/internal/serving/validate` derives the
attested requirements, catalog arms, and echoed snapshot from the request; lanes
with distinct profiles therefore still issue their own worker validation.
Attestation failures are memoized with the same keys, so a rejecting or unreachable
destination keeps failing every lane. The memo holds raw attestation responses only:
every lane still runs the full comparison against its own candidate composition,
profile policy, requirements, and policy arms. Each activation logs
`destination_validation_outcome`, `destination_validation_lanes`,
`destination_validation_http_calls`, and `destination_validation_cache_hits`. The
outcome is `blocked` when a destination refused a lane — validation stops there,
so those counts are partial — and `attested` when every lane the activation
reached was attested, including when a later proposal check rejects the change.

The legacy classifier `/readyz` response attests only the core identity and does
not satisfy this contract. Environment integration must deploy the full
classifier attestation endpoint before managed apply can pass; the controller
deliberately fails closed until then. Current default-off worker and legacy policy
operation do not require this new endpoint.

## Kept guarantees

| Guarantee | Why it stays |
| --- | --- |
| Generation CAS on the target state object | The only lost-update guard between concurrent applies |
| Immutable publish (`DoesNotExist` + read-back verify) | Approvals, history refs, and evidence point at bytes that can never be repointed |
| Strict decode (`DisallowUnknownFields` + trailing-data check) + `Validate` | Fails closed on real corruption or shape drift; byte-format drift is tolerated |
| `sha256(stored bytes) == ref.sha256` on the proposal object at apply/status | Reconciliation keys on the recorded proposal ref; the recorded digest must equal the activated bytes |
| Same-proposal `request_id` replay | Ambiguous CAS or output failures reconcile without a second activation |
| Evidence, build, and lane attestation verification at apply | The only integrity check on externally produced audit payloads |
| Live destination validation (worker `/internal/serving/validate`, classifier `/internal/serving/attestation`) | Registry bytes cannot prove a revision is live |
| Authoritative `ReadServingState` on every admission | The control-plane read must stay live; no stale fallback |
| Registry containment of every `ObjectRef` | Refs may not address objects outside the registry root |
| `previous_selection_set` binding + `withdraw_activations` chain | Proposals must name the exact incumbent; emergency pin withdrawal depends on the chain |

Dropped: canonical-JSON byte equality on manifests, digest re-verification on every
traversal read, the `request_id` uniqueness/conflict arm, `expected_generation` in
proposals, the `--approved-proposal`/`--workflow-actor` binding flags, the
`--validation-origin` allowlist, and the per-component `releases`/`classifiers`/
`bindings`/`profiles` publishes.

## Admission transaction

`ServingAdmissionRepo` is wired only in managed gateway mode; legacy startup never constructs it.
Every admission takes row locks in the same order — installation, key, subject/access, then
conversation — so concurrent admissions cannot deadlock. `Admit` fails the whole request when
either persistence or the authoritative release read fails; it never admits on partial state.

## Admission timing measurement

Every uncached worker admission emits exactly one `Serving admission timing` record at `Info`
from `ServingAdmissionRepo.Admit`, including denied and failed attempts. Durations are
monotonic (`time.Since`, never the database clock) and carry no request content — no
installation, key, subject, conversation or session identifier, no binding JSON and no
error text.

| Attribute | Meaning |
| --- | --- |
| `admission_total_ms` | Whole `Admit` call |
| `admission_tx_ms` | `BeginTxFunc` enter to return |
| `admission_lock_wait_ms` | Time in `GetServingConversationLock`; `0` when not persistent |
| `admission_gcs_state_read_ms` | Authoritative `ReadServingState` |
| `admission_gcs_selection_set_read_ms` | Sum of the selection-set reads |
| `admission_gcs_selection_set_reads` | Number of distinct selection sets read (2 when a previous binding names another activation); `0` when the worker served a prepared release without reading any |
| `admission_decide_ms` | `ServingAdmission.Decide` |
| `admission_projection_queries_ms` | Identity, lane-enrollment, channel-permission, plan and assignment projection SQL, measured up to the conversation lock so neither the lock wait nor the session-binding read is attributed to it |
| `admission_persistent` | Whether the request carried a conversation |
| `admission_outcome` | `admitted`, `denied` or `error` |
| `target`, `activation_id` | Serving target and admitted activation (empty when nothing was admitted) |

The span rule is positional: every projection query the transaction runs before the
conversation lock — including the installation lane-enrollment lookup that selects
`prod/weave-internal` — counts in `admission_projection_queries_ms`; the lock and the
session-binding read that follows it belong to `admission_lock_wait_ms` and the
remainder of `admission_tx_ms`. The lane lookup's inputs and result are not logged:
only the resulting `target` appears, never the installation id or the enrollment flag
and generation. `activation_id` is stamped only after the transaction commits, so a
stale-generation denial reports no activation.

The timing record measures authoritative cache misses. Workers cache persistent
admission decisions in a bounded 10,000-entry LRU for 30 seconds. Cache keys bind
installation, API key and canonical conversation identity. Anonymous turns always
consult primary. Concurrent misses share one bounded transaction; Postgres remains
responsible for binding convergence across processes. Invalidation prevents an
in-flight transaction from repopulating stale cache entries. Installation changes
use the existing broadcast subscription; release traffic changes publish fleet
invalidation. Missed delivery falls back to TTL expiry.

## Package invariants

These rules in `internal/policyregistry` are pinned by tests rather than source comments.

| Invariant | Pinned by |
| --- | --- |
| `policyregistry.ServingIdleLifetime` is measured from the last admitted request and matches the one-hour session-pin TTL: a rebind resets routing state, so it only happens once the provider prompt cache is cold | `TestSessionReleaseIdleBoundary` |
| `policyregistry.ServingDrainGrace` outlasts the longest (600 s) worker request | `TestServingDrainGraceOutlastsLongestWorkerRequest` |
| Every control-state read asks storage for the live generation; the held decoded and validated state is reused only when that answer names the same generation and CRC32C, and each caller gets its own activation map | `TestGCSServingStateDownloadsEachGenerationOnce`, `TestGCSServingStateDecodesEachGenerationOnce`, `TestGCSServingStateFollowsTheAuthoritativeGenerationOnTheNextRead` |
| Admission samples the database clock after the authoritative state and selection-set reads, so an activation during GCS I/O cannot appear to come from the future | `TestAdmissionSamplesDatabaseClockAfterAuthoritativeReads` |
| Anonymous turns bypass the admission cache; cache keys include the routing model; a racing miss cannot repopulate after installation or fleet invalidation; a leaving caller does not cancel the shared binding transaction | `TestAdmissionCacheSendsEveryAnonymousTurnToPrimaryAdmission`, `TestAdmissionCacheGlobalInvalidationDuringMissDoesNotRepopulate`, `TestAdmissionCacheCallerCancellationDoesNotCancelSharedBinding` |
| Shared credentials keep the legacy preference-key bytes; personal subjects survive key rotation but are scoped per installation | `TestAdmittedCredentialIdentityKeepsSharedKeyBytesAndScopesPersonalSubjects` |
| A repeated withdrawal keeps the original `withdrawn_at` and replacement | `TestRepeatedWithdrawalKeepsOriginalWithdrawalMetadata` |
| Every rollback-scoped proposal, and any proposal withdrawing activations, must name a source release that a retained activation served for the same target and profile | `TestRollbackSourceRequiredForRollbackScopeAndAnyWithdrawal` |
| `policyregistry.RoutingControlsDigest` ignores order and duplicates; a controls change rebinds a pinned conversation | `TestRoutingControlsChangeRebindsPinnedConversation` |
| Max never admits experimental classifiers | `TestRoutingModelAdmissionBindsInternalBoostButNotMax` |
| Classifier identity equality includes alternate variants, so a retained release cannot change its model | `TestClassifierIdentityEqualityIncludesAlternateVariants` |
| Classifier worker origins are exact `https://<host>` Cloud Run hosts of the worker service or its tagged revisions; a longer service name is rejected | `TestDecodeClassifierRuntimeBindingFailsClosed` |
| Destination attestations, including failures, are memoized per revision binding for one activation only | `TestActivationMemoizesDestinationAttestationsPerRevisionBinding`, `TestActivationMemoizesDestinationFailuresFailClosed` |
| A directory export writes the head last and atomically, so a failed export keeps the working head | `TestWriteDirectoryReleaseKeepsWorkingHeadWhenObjectWriteFails` |
| Runtime-cache eviction never changes a request's pinned snapshot | `TestServingRuntimeCacheEvictsWithoutChangingPinnedSnapshots` |
| A worker that holds a prepared release serves it without reading its selection set, candidate or classifier release again; a release or lane it has not prepared is read and fails closed; live control state still decides every uncached admission | `TestWarmWorkerDoesNotReadItsReleaseAgain`, `TestWorkerFailsClosedOnAReleaseItHasNotPrepared`, `TestWarmWorkerFollowsLiveControlState`, `TestSelectionSetReuseIsBoundedAndNeverMutated` |
| A held selection set can only admit a lane whose prepared snapshot the request already has; every other decision is made from registry reads, so a refused admission writes no session binding it would not have written before | `TestRefusedAdmissionLeavesNoBinding`, `TestEvictionDuringAdmissionLeavesNoBinding`, `TestCanceledAdmissionLeavesNoBinding` |

## Local verification

Managed admission is enabled by `ROUTER_SERVING_TARGET`. Bootstrap validates exact
worker image, revision, configuration and all profile lanes. `/startupz` becomes
available after initialization; `/livez` is the process responsive check.
`/readyz` retains database/strategy diagnostics; exact proposal validation
uses the internal service token in addition to Cloud Run identity. The classifier
remains IAM-private. Request limits, capacity permits and streaming deadlines are
owned by the worker.

### Product compatibility and retention

Workers preserve inference, catalog/roster/preview, subscription, analytics,
session costs and feedback endpoints. Client serving and test headers are consumed
at the authentication boundary and never confer ordinary admission authority.

Retained conversations preserve immutable policy, classifier and admission
attribution, while the current fleet code serves them. No historical worker hop is
performed. Physical revision identity remains mandatory for preparation and
promotion validation. Historical policy/classifier artifacts remain retention
roots. Rollback switches the target worker service's default traffic and verifies
exactly one 100% revision; other fleets remain independent.

### Automated checks

```bash
go test ./internal/policyregistry ./internal/servingvalidate ./cmd/policyctl
go test -race ./internal/policyregistry ./internal/servingvalidate ./cmd/policyctl
go vet ./internal/policyregistry ./internal/servingvalidate ./cmd/policyctl
```

In CI these run inside the `Go checks` job, which is path-gated: the `Test`
workflow classifies the pull request's base..head diff with
[`scripts/go_ci_relevance.sh`](../scripts/go_ci_relevance.sh) and skips
`Go checks` only when no changed file can reach Go compilation (no `*.go`,
`go.mod`/`go.sum`, `db/**`, `scripts/**`, `Makefile`, `Dockerfile*`, sqlc or
lint config, nothing inside a Go package directory, and not the workflow
itself). Every serving-control change touches Go, so the commands above always
run for them. `Inference boundary` and the aggregate `Test` check stay
unconditional, and push, merge and `workflow_dispatch` runs gate everything ON.

Go checks are gated by `scripts/go_ci_relevance.sh`; the retired gateway has no
build, Dockerfile, package closure or CI job.

Tests include a real Cloud Storage client against an ephemeral local JSON API
fixture, immutable publish collisions, generation-CAS conflicts, exact-generation
reads, v1/v2 dual decode and the lazy state-path bootstrap, private TLS endpoint
validation/redirect rejection, auxiliary/config mismatches, no-write dry-run publish
and apply, emergency rollback, rollback through `apply`, selection-set layout-floor
rejection, superseded idempotent
retries, removed-verb rejection, and committed-output failure reconciliation. They
do not establish live IAM, image attestation, infrastructure ownership, or
environment-local latency; those remain authorized rollout checks.

## Shared code cohorts and roster configuration (selection v3)

The ordinary production code cohorts are `prod/weave-internal` and `prod/stable`.
Staging retains its existing target. Customers and subscription profiles are roster
configuration within a cohort. Internal and stable may run different candidates;
all customers on a target share one worker image and physical worker/classifier
binding. Historical revisions still serve retained conversations.

`router_serving_selection_set_v3` is an opt-in schema in the existing
`selection_set` artifact family:

| Field | Meaning |
| --- | --- |
| `schema_version` | `router_serving_selection_set_v3` |
| `target` | Existing managed target |
| `code` | `candidate` ObjectRef plus the existing LaneBinding fields: `project`, `region`, `router`, `classifier`, `attestation` |
| `default_policy` | Immutable PolicyObject: `uri`, `sha256`, `generation`, `schema_version` |
| `profiles` | Explicit map of authenticated profile UUID to PolicyObject; `{}` is valid |

The candidate stays `router_serving_candidate_v2`. Its `selection_policy` remains
its immutable bootstrap/build policy. The v3 set's `default_policy` or selected
profile policy is the **effective** roster. All policies must satisfy that
candidate's requirements and classifier taxonomy, and every arm must exist in the
selected worker's Go catalog. A profile cannot specify a candidate, revision or
classifier. Invalid, unavailable or incompatible assignments fail closed; there
is no fallback to another profile or the default roster.

Admission still reads the installation/plan assignment from authenticated primary
storage. Clients cannot select a profile through headers. The existing session and
assertion tuple represents v3 without a database or wire migration: `release` is
`code.candidate`, `binding` is the selection-set ObjectRef, and a named profile's
`profile` is that same set reference. The signed profile key selects the immutable
policy within it. Worker credential and target validation precede snapshot loading.

The runtime cache keys include target, profile key and full immutable references
(including generations). Concurrent customers cannot replace each other's policy.
Eviction reloads the admitted reference, rather than a newer head. Managed roster
discovery uses the request snapshot; the legacy global TTL source is not used.
Policy SHA/schema/roster attribution comes from the effective policy, while release
attribution continues to name the shared candidate.

### Promotion and independent roster rollback

Candidate and proposal v2, control state v1, assertion v1, worker validation and
classifier wire contracts remain unchanged. `publish-release` fills `code.candidate`
for a v3 set, leaving the policy references untouched. For a roster-only update,
reuse the already-published candidate and publish only the set and proposal.

| Proposal scope | V3 contract |
| --- | --- |
| `roster` | Change `default_policy`; preserve profiles and the exact code candidate/binding. `source_candidate` names that shared code candidate. |
| `profile` | Register or change only `profile_key`'s policy; preserve default, all other profiles and exact code candidate/binding. `source_candidate` names shared code. |
| `router` | Move all customers together to the source image/provenance and one new worker revision; retain effective policies, requirements and classifier. |
| `classifier` | Reuse the worker and effective policies; validate the new classifier against every roster. |
| `full` | Preserve the complete profile inventory; full promotion reuses the exact source candidate. |
| `custom` | Use the exact reviewed selection set. It may retire only the legacy Boost profile key while preserving every remaining lane's exact policy. |
| `rollback` | Restore the exact previously activated selection set on the same target. This may restore code as well as configuration. |

To roll back only a roster while retaining current code, publish a `roster` or
`profile` proposal selecting the prior immutable policy. No image build or customer
revision is required. Existing eligible conversations retain their original policy,
classifier and worker selection across either forward promotion or rollback. New
conversations use the current assignment. Preserve assignment generations during
roster content updates: changing enrollment, authorization, entitlement or profile
assignment generations deliberately triggers the existing rebind behavior. So does
changing the installation's allowed models, excluded models, excluded providers or
routing strategy: admission compares a digest of those controls, so a pinned
conversation cannot keep a roster that no longer overlaps the customer's models.
Bindings persisted before the digest existed keep their pin.

A conversation keeps its activation while it stays active and rebinds to the
current activation once it has been idle for one hour, the session-pin prompt-cache
window. Supersession age alone never forces a rebind; explicit withdrawal is the way
to move active conversations immediately. In-flight requests drain on the old worker
revision for at least 15 minutes. Preserve every policy, selection set, candidate,
classifier artifact, physical revision and bootstrap closure referenced by eligible
sessions, feedback attribution or the supported rollback history. Cache eviction
is not permission to delete an artifact. This runtime performs no history garbage
collection.

**To stop a release, withdraw its activation. Deleting its artifacts does not stop a
warm worker.** A worker that has prepared a release can keep serving it from memory
until the worker restarts or evicts it, even if its selection set, candidate or classifier
release is deleted or becomes unreadable. A withdrawal reaches warm workers without a
restart. It can take up to 30 seconds to reach every new request, because admission
decisions are cached that long.

**Withdraw first. Never delete the selection set, candidate or classifier release of a
live or retained activation.** `serving apply` reads the outgoing release before it
changes anything. Once one of that release's objects is gone, it refuses every new
proposal for the target, including the withdrawal, while warm workers can keep serving
the release and binding new conversations to it. If that has already happened, restart
the workers: a cold worker refuses the release, and a worker whose deployment names it
does not boot. Conversations bound to a deleted selection set then cannot be moved and
must be started again.

### Reader gate and deployment integration

V1/v2 decoding and v2 profile/candidate equality remain unchanged. New binaries can
serve old sets. Old binaries cannot decode v3: keep writing v2 while they coexist
on a target. Before the first v3 activation, upgrade **all** target-state readers
(workers and controller/policyctl), destination workers and private deployment
normalizers/verifiers. An old stable worker may continue on v2 while internal uses
v3, provided shared readers understand both. Keep old workers available only for
their compatible retained selections.

Returning the current selection to v2 does not permit an old binary rollback:
retained v3 sessions, feedback, bootstrap refs and rollback history still need v3
readers. Roll back configuration or code using compatible binaries and exact
historical references. Never rewrite content-addressed artifacts or discard history
to make an old reader appear compatible.

The private integration PR must:

1. Pin this public runtime and upgrade workers and controller/policyctl
   before enabling v3 writes. Preserve candidate build attestations, invocation-time
   verified internal candidate selection and manual stable promotion without rebuild.
2. Extend selection normalization, candidate composition, roster promotion and
   publication to v3. In v3 roster/profile proposals, use the existing shared code
   candidate as `source_candidate`; read effective policies from the set.
3. Bind app capabilities to immutable metadata for the actual shared code candidate.
   Roster changes reuse image capabilities. Verify every effective policy, classifier
   compatibility, revision readiness/identity and worker traffic. Retain the Cloud
   Run controller execution evidence; no new executor receipt is assumed.
4. Configure the internal/stable shared worker topology and retain historical
   revisions and artifacts through session and rollback windows. Validate customer
   isolation, retained/new conversations and independent roster rollback during
   controlled rollout acceptance.
5. Retire legacy resources only after proving caller migration and retention/rollback
   safety. This public runtime merge does not activate the private deployment.

### Why the selection pointer and controller remain

Cloud Run traffic cutover does not provide authenticated roster assignment,
per-conversation policy/classifier retention, exact serving attribution or atomic
configuration rollback. Keep the selection-set CAS, immutable activation history,
authoritative admission, policy retention and exact preparation validation.
V3 removes per-profile candidate/binding duplication from new configuration; it
retains legacy readers and historical profile bindings for sessions and rollback.
No app deployment-time prerequisite gate or routine production live-request test
is introduced. Implementation tests are separate from live rollout acceptance.
## Classifier service (selection v4, candidate v3, classifier API v5)

`router_serving_selection_set_v4` separates the Router's code and policies from the
classifier. Its `code` names a `router_serving_candidate_v3` (Router image,
requirements, supported classifier API majors, provenance) and the Router
`RevisionBinding`; it no longer carries a classifier revision. Its `classifier`
field is a `ClassifierServiceBinding`:

| Field | Meaning |
| --- | --- |
| `release` | ObjectRef of an immutable `classifier_releases` manifest (API major 5, wire schema `policy_router_v5`, taxonomy, per-variant artifact ID/SHA-256 and model `WeaveDataRef`s) |
| `enabled_variants` | Sorted, unique variants this target may serve; must include `primary` and exclude internal-only variants on customer targets |
| `service_url`, `audience` | Retired gateway fields. Optional; validated when present for historical sets, never dispatched to |

`default_policy`, `strategy_policies` and `profiles` keep their v3 meaning. V1–v3
sets still decode and serve unchanged, and resolve no runtime binding.

Each Router commit declares the candidate requirements its code satisfies in
`docs/ROUTER_CANDIDATE_REQUIREMENTS.json` (`router_candidate_requirements_v1`),
generated from `policyregistry.BuiltRouterCandidateRequirements` and
`policy.SupportedClassifierAPIMajors` by `make generate-candidate-requirements`.
A publisher building a `router_serving_candidate_v3` for that commit copies
`requirements` verbatim. A router-only promotion may change
`supported_api_majors` (the source candidate's set is used), but preparation
still requires the selected release's API major.

### Direct worker binding

There is no classifier gateway. For every v4 selection the Router reads the
release's runtime binding from the same serving registry:
`runtime_bindings/<environment>/classifier_releases/<release_sha256>.json`
(`router_classifier_runtime_binding_v1`, published by the classifier release
workflow). The reader records the object's exact generation and payload SHA-256 and
fails closed when the binding is missing, unparsable, has unknown fields, names
another release, environment or project, or is not canonical:

- `worker_url` and `worker_audience` are bare HTTPS Cloud Run origins of the
  `router-classifier-worker` service: lowercase host, no credentials, port, path,
  query, fragment or trailing slash;
- `worker_revision` is the tagged Cloud Run revision that loaded the release;
- `image_digest` is `sha256:<64 hex>` and `configuration_sha256` is a digest.

The selected lane's v5 client calls `worker_url` with a Google ID token minted for
`worker_audience`. URLs come only from registry objects; no request, header or
caller field can supply one. The session pin is unchanged: the selection set names
the release, and the release names its runtime binding.

The publisher creates each binding once (create-only, identical bytes on retry), so
the Router caches a prepared v4 snapshot per admitted selection without re-reading
it. Moving a release to another worker revision means publishing a new release and
activating a selection that names it.

### Activation and per-request identity

`serving apply` attests each v4 lane against the runtime-bound worker before the
CAS. `GET /internal/serving/attestation?release_id=<release>` must return
`router_classifier_worker_attestation_v1` with status `ready` and the binding's
environment, release, worker revision, image digest and configuration digest, and
the release manifest's artifact ID/SHA-256 for every enabled variant.
`GET /v5/capabilities` must report the selection, release, wire schema, taxonomy,
class order, enabled variants and preview support. Both attestations are
memoized per activation.

Every successful `/v5/classify` and `/v5/preview` response must echo the pinned request,
selection, release, variant, taxonomy, artifact ID and artifact SHA-256. Any
mismatch is `ErrPolicyPinUnavailable`: the request fails closed and does not fall
back to the default roster. Ordinary classifier unavailability (warming, timeout,
`classifier_unavailable`) keeps the existing degradation policy.

Each classify/preview attempt sends its remaining budget as
`X-Weave-Classifier-Timeout-Ms` (whole milliseconds, at least 1). The v5
classifier API bounds inference by it, answering 503 `classifier_unavailable`
when it expires, and rejects a malformed or out-of-range budget with 422 before
inference.

### Per-turn recipe telemetry

A release ID alone does not say what served a turn. A retained conversation runs
the current worker code with its historical policy and classifier. Each managed
turn therefore records the recipe that ran, in nullable columns on
`model_router_request_telemetry` (migration `0168`):

| Column | Source |
| --- | --- |
| `worker_revision`, `worker_image_digest`, `worker_configuration_sha256` | The attested identity of the worker that admitted the request |
| `serving_policy_sha256` | The selection policy that scored the turn. Turns without a classifier decision use the admitted snapshot's policy |
| `effective_strategy` | The strategy that won precedence (plan, then installation, then managed default). Unscored and passthrough turns record the resolved request strategy |
| `classifier_release_id`, `classifier_enabled_variants` | The classifier release and its enabled variants (sorted, comma-joined). Both come from the admitted snapshot |
| `flag_overrides_sha256` | Content digest of the installation's stored flag overrides; NULL when it has none. A per-request `x-weave-flag-overrides` overlay is not included. Deployment defaults are covered by `worker_configuration_sha256` |

Every column is NULL outside managed serving. Beta-versus-stable comparisons
group by these columns together with `serving_target` and `requested_model`,
because the host decides the channel and a model name alone does not.

`policy_shadow_decisions` gains nullable `serving_target`, `requested_model` and
`serving_release_id` columns in the same migration. Shadowing behavior is
unchanged.

### Release response headers

`GET /v1/display-settings`, the route the installer status line reads, may answer
with `X-Weave-Release-SHA` and `X-Weave-Policy-SHA`: the first 12 hex characters
of the admitted release and policy digests. The status line shows them next to its
channel badge so a user can quote what served them. They appear on that route
only: never on model, inference, routing or discovery responses, and never on a
4xx or 5xx refusal, so an API client of the installation cannot read the
deployment's release from its own traffic.

On `/v1/display-settings` the headers appear only when the installation has
`serving_release_headers_enabled` set (default false) and terminal surfaces are
not hidden for the caller: a blind experiment (for the caller or, for an
unidentified caller, the installation), `hide_terminal_surfaces`, or upstream
gateway mode removes them, exactly as it sets `hide_terminal_surfaces` in the
response body. `ServingReleaseHeadersVisible` in
`internal/ingress/terminal_surfaces.go` is the one predicate to extend.

`serving_release_headers_enabled` is a temporary opt-in. Its owner is serving
admission. It is removed, or promoted to a documented permanent per-installation
setting, once the release-attribution rollout is decided.

## Self-hosted export

`policyctl serving export-selfhosted` turns one managed activation into a
directory serving registry that a self-hosted router reads through
`ROUTER_SERVING_REGISTRY_URI=<dir>`. The managed validators are unchanged;
the export satisfies them by writing new objects rather than relaxing any check.

Objects are copied byte for byte unless an explicit image rebind applies. Each
unchanged copy must still hash to the digest the source selection set pinned, or
the export fails:

- the v3 router candidate, unless `--rebind-router-digest` selects a different router image;
- the v1 classifier release, unless `--classifier-image-digest` selects a different classifier image;
- the default, profile and strategy policies, always unchanged.

Pass `--previous <dir>` with the export the install currently runs. Its objects
and activations are carried forward, the earlier activations are withdrawn in
favor of the new one, and saved sessions rebind on their next turn instead of
failing on an unknown or changed activation. Activation IDs derive from the
selection set and sequence, so re-exporting the running release is a no-op.

Written fresh, bound to the self-hosted worker:

| Object | Why it cannot be copied |
| --- | --- |
| Selection set (`router_serving_selection_set_v4`) | `code` names prod's project, region, Cloud Run revision and HTTPS origins, which `PrepareWorker` compares with the worker identity. The rebound set keeps the candidate, release, enabled variants and policies and replaces `code` with `--worker-project`, `--worker-region`, `--worker-revision` and the router digest. The classifier `service_url`/`audience` are dropped; the runtime binding supplies the URL. |
| Serving state | Prod's state carries every retained activation and its proposals. The export writes one activation (sequence 1) whose `request_id` is the source activation ID. |
| Classifier runtime binding | Prod's binding names the Cloud Run classifier worker. The export binds `--classifier-url` and the release's runtime image digest. A directory store skips the managed Cloud Run origin and project checks, as it already does for the local stub. |
| Provenance artifact (`router_selfhosted_export_provenance_v1`) | The source configuration and attestation live under `artifacts/sha256/`, a layout the directory store does not serve. One artifact records the source target, activation, selection-set ref, configuration ref and attestation ref, and serves as the worker configuration, code attestation and activation proposal ref. The router reads it at boot to report `serving_source` on `/v1/version`. |

By default, `--router-image-digest` must equal the copied candidate's
`router_image_digest`, so a self-hosted install runs prod's exact router image.
The opt-in `--rebind-router-digest` allows a different custom build. The exporter
then writes a replacement candidate with that digest and empty build provenance,
rather than attributing the managed build's attestation to the custom image.
`PrepareWorker` reads back and validates the replacement binding. Only `v4`
selection sets (classifier API v5) can be exported.

The output directory must be empty. It holds the registry objects, `registry_root`
(a label, `gs://weave-router-selfhosted/serving`; the directory store never reads
GCS), and the classifier service's local inputs:

- `classifier/release.json`: the classifier release manifest bytes.
- `classifier/selection.json`: the rebound selection-set bytes. The router sends
  SHA-256 of these bytes as `classifier_selection_id`, and the classifier's local
  resolver keys its selection on the same bytes, so the two ids match by
  construction.

Stdout is one JSON document:

```json
{
  "router": {
    "image_digest": "sha256:…",
    "rebound": true,
    "rebind_reason": "router image … differs from the candidate image …; candidate re-bound to the customer image",
    "rebound_from": {
      "image_digest": "sha256:…",
      "router_revision": "<40 hex>",
      "weave_revision": "<40 hex>",
      "build_attestation": {
        "uri": "gs://…/artifacts/<sha256>.json",
        "sha256": "<sha256>",
        "generation": 1
      }
    }
  },
  "router_env": {
    "ROUTER_SERVING_TARGET": "prod/stable",
    "ROUTER_SERVING_PROJECT": "selfhosted",
    "ROUTER_SERVING_REGION": "local",
    "ROUTER_SERVING_REVISION": "selfhosted-router",
    "ROUTER_SERVING_IMAGE_DIGEST": "sha256:…",
    "ROUTER_SERVING_CONFIGURATION_URI": "gs://weave-router-selfhosted/serving/artifacts/<sha256>.json",
    "ROUTER_SERVING_CONFIGURATION_SHA256": "<sha256>",
    "ROUTER_SERVING_CONFIGURATION_GENERATION": "1",
    "ROUTER_SERVING_SELECTION_SET_URI": "gs://weave-router-selfhosted/serving/artifacts/<sha256>.json",
    "ROUTER_SERVING_SELECTION_SET_SHA256": "<sha256>",
    "ROUTER_SERVING_SELECTION_SET_GENERATION": "1"
  },
  "classifier": {
    "image_digest": "sha256:…",
    "package_uri": "gs://…/package.tar.gz",
    "package_sha256": "<sha256>",
    "release_manifest_path": "classifier/release.json",
    "selection_path": "classifier/selection.json",
    "rebound": false
  },
  "classifier_env": {
    "CLASSIFIER_LOCAL_RELEASE_MANIFEST_PATH": "classifier/release.json",
    "CLASSIFIER_LOCAL_SELECTION_PATH": "classifier/selection.json"
  }
}
```

`router_env` values go to the router as-is, plus `ROUTER_SERVING_REGISTRY_URI`
pointing at the copied directory. `classifier_env` paths are relative to `--out`;
the deployment prefixes them with the directory the classifier service mounts.
`router.rebound` is `false` when the candidate is copied unchanged. With an actual
`--rebind-router-digest` override it is `true`, `router.rebind_reason` says why,
and `router.rebound_from` preserves the managed candidate's `image_digest`,
`router_revision`, `weave_revision` and `build_attestation` as source metadata.
The replacement candidate itself has empty provenance, so it never presents the
managed build attestation as the custom build's own.
`classifier.rebound` is `false` when the release is copied unchanged, which happens
when `--classifier-image-digest` is omitted or equals the release's runtime image.
When it differs, the release is re-bound to that digest and `rebind_reason` says why.
`classifier.image_digest` is the classifier image the release pins, which the
classifier service must report as `CLASSIFIER_IMAGE_DIGEST`. The command does not download
the classifier package; fetch `package_uri` separately and verify it against
`package_sha256`. Running the export twice against the same activation produces
identical bytes.

## Internal production plan tests

`ROUTER_TEST_PLANS_ENABLED` defaults to false. It enables internal launch
preparation and grant admission on managed workers with billing. Grant admission
uses server-owned exact test scope, independently of ordinary entitlement scope.
Enabling this setting is an operational action separate from implementation.

Internal tools require the existing `/internal/v1` shared-token authentication.
They list eligible personal subjects, preview an exact selection, prepare a
confirmed one-hour grant, and revoke a grant. Eligibility requires a complete,
active, internally enrolled credential subject, installation access, an existing
personal routing key, and an enabled positive isolated test budget. Budget
provisioning/funding is an explicitly authorized administrative action; preparation
creates only the short-lived grant and never changes entitlements or issues keys.

Stable, Max and Boost are typed test selectors, separate from subscription plans.
Every test targets `prod/stable`; enrollment authorizes access without projecting
the ordinary internal lane. Max uses its server-owned profile; Boost uses the
target's default policy while retaining Boost as the test billing identity.
Preparation re-resolves the preview, and each admission checks the grant digest,
current eligibility, single bound session, expiry/revocation and exact retained
activation/profile/policy. There is no fallback to a current head.

`X-Weave-Test-Grant` and `X-Weave-Test-Session` are consumed by worker auth.
The worker strips provider credentials and client email attribution, verifies the
grant before subscriber resolution and avoids provider-secret lookup. Only the
server-resolved test scope selects identity, plan, session and billing subject.
`/v1/test-plan/validate` loads the exact snapshot without inference.

Test inference is prepaid-only, uses `internal_test_budgets` and
`internal_test_credit_ledger`, and meters the authenticating key's spend atomically.
Missing or disabled test funding fails closed. Customer balances, allowance,
linked subscriptions, BYOK, overrides and autopay cannot fund tests. Settlement
of already admitted work remains possible after disabling the budget. This path
tests routing and model eligibility; subscriber included-allowance enforcement
remains owned by the ordinary subscriber tests.

The synthetic database check lives in `scripts/internal_test_plan_check` and
requires `ROUTER_TEST_DATABASE_URL` naming a disposable loopback database.

## Broad model warmup

`go run ./cmd/router-warmup` prints a full catalog warmup plan without network
calls. Each reasoning model uses its least supported declared effort; GPT-5.4 Pro
uses `medium`. The tool continues across failures and reports them together.
Deployment owners can explicitly execute against each isolated fleet with
`ROUTER_WARMUP_API_KEY` and `-execute -origin <fleet-origin>`; this incurs live
inference costs and is separate from service startup.

Startup loads required artifacts and clients, then prepares database/provider
connections before listening. Provider preparation sends credential-free HEAD
requests through retained transports to exercise DNS/TCP/TLS; any HTTP response
proves connectivity only. Provider preparation is bounded and warns on failure
without aborting boot. `/startupz` requires a successful PostgreSQL ping within
two seconds on each request, returning 503 while the database is unreachable
and permitting startup once it recovers. The process stays running during a
database outage; `/livez` remains independent of all dependencies.
Startup performs no synthetic generation, embedding or HMM
inference, and does not establish a first-inference latency guarantee.
Probes never repeat artifact initialization or perform inference.
