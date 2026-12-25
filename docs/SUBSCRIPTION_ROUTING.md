# Subscription routing

Every newly registered subscription has a verified user owner. Account management
uses the verified personal key subject and a live installation membership check;
client identity headers cannot grant management rights. Unassigned historical
accounts remain visible for administrator assignment but never enter serving.

Each request reads candidates from the primary database: the requester's personal
accounts plus accounts registered to the installation whose owners remain
active members. The key owner's seats get no priority: one pool is ranked
together, so a key shared by several people does not drain its owner's seat first. Organization sharing defaults on; disabling sharing retains
personal capacity. A personal key borrows shared capacity only while its owner
is still an active member; a live installation-shared key (no credential
subject) borrows it whenever sharing is on. Enrollment keys are attribution only and do not partition
serving pools. Refresh, quota, cooldown, and rotation use physical account identity.
For routed requests, resolving a caller-presented OAuth credential does not bypass
linked-account selection: the authorized pool serves first and rotates accounts
on failure. The caller's credential remains available if no admitted linked seat
can serve. Explicit own-plan model picks retain their caller-login funding rule.
The ten-second admission budget is shared across account and model alternatives,
including executor re-entry. Only credential leasing consumes it; time spent
running provider inference does not prevent another eligible seat from being tried.
An admitted attempt finishes under provider timeouts and the caller deadline.
Linked account/model pairs are attempted once per request, within its admission snapshot.
Budget expiry refuses further admission; it never grants permission to buy API.

Across the pool, selection prefers observed included headroom,
then unknown quota, then spent or billable quota. Among equally healthy seats,
less in-flight work takes priority, followed by the earliest active quota reset
and lower peak utilization across active windows. Unknown seats rotate ahead of
affinity until observations distinguish them; affinity breaks remaining ties. The next expiry and
peak utilization are independent signals: a lightly used five-hour window can
expire before a more utilized weekly window.

One lower-ranked unknown or idle seat may receive an ordinary inference attempt
after nine other selections, at most once every 30 seconds per requester,
installation and provider. A seat must have been idle for five minutes, or never
selected on this replica. Exploration may pick any pooled seat
and never promotes known spent, billable, disabled, cooling or excluded seats.
It adds no network probe; Codex's existing preflight publishes validated
account-wide utilization and actual reset times to the quota observer.
Reservations include credential acquisition and end on failure or lease release.
Load, observations and exploration are replica-local advisory signals.

Structured subscription events record bounded candidate comparisons, observation
and expiry timestamps, selection reasons, credential-lease timing, and failed
as well as successful inference attempts. Codex preflight timing is logged
separately. These logs complement winner-attributed request telemetry; they do
not establish fleet-wide utilization or latency improvement by themselves.

Automatic alternatives reuse the existing policy's request-compatible ordering
and preserve the selected quality tier, tool/context exclusions and provider
allowlist. Explicit models stay fixed. Boost follows stable source ordering; Max
retains its existing subscription exclusion. After eligible included capacity is
positively quota-exhausted, authorized API capacity serves the originally selected model unless
subscription-aware model sets are configured. Each set is stored as the
models unchecked for that state, so a newly deployed model joins both sets
until someone excludes it. With those sets enabled, the
active set is a preference for included Claude/Codex targets and the exhausted
set limits paid fallback. Any request-compatible model a live subscription can
serve stays eligible on included capacity, so a failed active-set model is
rescued by another included model before paid fallback. Exhausting Claude does
not make its models eligible for paid use while Codex remains available. Every
selected included target must actually use a subscription; after included
targets are unavailable, the router selects a request-compatible model from the
exhausted set, subject to the same funding authorization. The installation allowlist and request safety constraints still
apply to both lanes. An empty exhausted set refuses paid fallback. Disabling the sets retains
ordinary routing; Max continues to ignore linked subscriptions and these sets.
Paid switch handover summaries respect the exhausted set instead of silently
buying an active-only model. If a switch summary is rejected, the original
history is preserved. Committed streams are never replayed, and
terminal upstream failures are accounted as errors.

A model the user picked in the client (sent with `X-Weave-Model-Passthrough: 1`
and served as-is) funds the way the native client would. On the caller's own
Claude/ChatGPT login it stays on that login (unless a `key_first` key for that
provider is connected, which pays instead): observed exhaustion or paid
overage does not move it off, Codex may spend that login's own credits, and the
provider's own refusal reaches the client instead of a metered rescue. Without
a login for the served provider it funds like a routed request (the managed
pool's included quota, then Weave credits). The installation setting
`picked_model_credit_fallback_enabled` restores the routed funding rules for
picks. A picked model the installation cannot serve as-is is routed instead and
funds as routed traffic. A Codex `/model` pick (`X-Weave-Codex-Native-Model-Pin: 1`)
served as selected funds the same way.

The installation setting `weave_credit_inference_enabled` decides whether
Weave's own provider keys, paid from Weave credits, may fund a turn at all.
Installations that existed before the setting keep it on; new installations
start with it off. While it is off, routing only considers providers that a
connected provider key or the caller's presented or linked Claude/ChatGPT plan
can pay for, and the dispatch check refuses any remaining deployment-key
attempt with a 402 (`ErrWeaveCreditsDisabled`) before provider I/O, so nothing
is debited. A forced or picked model no customer credential can serve gets the
same 402. Self-hosted deployments never apply it.

Native OpenAI Codex and Anthropic adapters accept subscription OAuth credentials.
Anthropic-compatible bearer gateways do not advertise native Claude subscription
support.
An adapter's subscription capability describes transport support, not a guarantee
that the provider cannot charge extra usage. Codex checks the authenticated
read-only `/backend-api/wham/usage` endpoint
before each inference attempt. Missing, unavailable, malformed, or exhausted
included quota skips that account even when purchased OpenAI credits are present,
by default. A self-hosted operator can explicitly set
`ROUTER_CODEX_ALLOW_EXTRA_CREDITS=true` to permit available subscription credits.
For attempts that require extra credits, the authenticated usage response must
report `has_credits=true` (the numeric
balance may be hidden), or unlimited credits. When a balance is reported,
it must be a positive finite number. Unknown quota, exhausted model-specific
quota, workspace/member spending limits, and provider authentication or quota
rejections still block the attempt. Unavailable credits block attempts that need
extra credits; they do not block remaining included usage. This setting affects both enrolled Codex
accounts and caller-presented Codex subscription logins on that self-hosted
deployment. Available subscription credits are tried before any separately
authorized OpenAI API-key fallback. It neither buys credits nor authorizes
API-key fallback. Provider-side balances and spending limits remain authoritative.
The same check covers matching model-specific limits using the final upstream
model after aliases. A model-specific rejection rotates the attempt without
marking the whole account exhausted or placing it on cooldown. Claude accounts with no
quota observation may serve. Claude subscription identity comes exclusively from
the authenticated `/api/oauth/profile` response's `organization.organization_type`:
`claude_pro`, `claude_max`, `claude_team`, or `claude_enterprise`. OAuth presence,
organization names, rate-limit tiers, quota windows and overage headers never
establish identity. Profile readings are cached per credential for five minutes;
unknown or failed reads are retried after fifteen seconds. While
`claude_enterprise_only` is enabled, an unknown Claude profile cannot authorize
paid fallback for that Claude turn.

`claude_enterprise_only` applies only to a provider-verified Enterprise account,
keeping its requests on that account through provider-authorized overage. The
organization flag cannot make an ordinary or unknown seat Enterprise, including
in mixed shared pools. Organizations may explicitly disable the policy to permit
Weave-funded fallback. Pro, Max and Team seats retain ordinary included-quota,
account rotation and authorized paid-fallback rules.
Requests with no registered or caller-presented Claude subscription credential
continue to use normal API funding. Each BYOK key carries a funding priority
(`funding_priority`): a `key_first` key retains precedence over caller OAuth,
linked accounts and Enterprise-only billing, including an explicit organization
override; a `plan_first` key (the default for newly connected keys) leaves
those subscriptions first and funds only turns no subscription can serve, such
as another provider's harness routed to this provider, or a plan with quota
exhaustion evidence. Anthropic keys connected before funding priorities were
introduced are `key_first`; OpenAI keys default to `plan_first`.
A key's `last_used_at` is stamped (at most once a minute per key and replica)
after it successfully serves a request; a turn on a subscription, a caller
credential or the deployment key does not count.
In Enterprise-only mode observed included-quota exhaustion does not suppress a
Claude account, while an actual provider refusal remains authoritative. Claude
turns fail if their account cannot serve them; retry, failover, and auxiliary
dispatch cannot charge them to Weave credits or another provider. The setting
is ignored while subscription routing is disabled and does not change funding
for independently selected non-Claude models. With Enterprise-only off, quota
failures rotate to another eligible account before authorized Weave-funded API
capacity serves the selected model. Depleted Weave credits
prohibit paid API fallback, not subscription use.

## Shared team keys

A team can run on one installation-shared key instead of one key per person.
A shared key has no credential subject: it names no person, and whoever created
it is metadata only. Organization administrators create shared keys in Weave on
every plan; personal keys stay available and an organization may hold many of
both.

- **Seats.** Traffic on a shared key draws from the organization's shared pool
  whenever sharing is on. No seat, including its creator's, gets priority.
- **Payment.** A shared key has no subscriber of its own. If the reported
  email matches a projected member of the same installation, the router
  checks that member's included allowance. A personal key always selects
  its own subscriber for this check, regardless of the reported email.
  Without a match on a shared key, or if the selected subscriber has no
  plan or has exhausted their allowance, no included allowance applies.
  A linked seat can still serve the turn. Paid fallback is subject to
  the organization's prepaid balance and applicable spend caps.
- **Client identity.** The email or Claude account UUID a client reports
  becomes a router user id. On any key it is self-declared and unverified: it
  labels telemetry and attribution and keys soft per-user controls (spend-limit
  overrides, model lists, routing policy, experiments). It never establishes
  subscription ownership or seat management. Billing ownership has one
  exception, on shared keys only: the reported email selects whose included
  allowance is checked for the turn (see Payment). That selection is a deliberate
  intra-organization trust trade-off — within one organization the email is
  trusted, so any holder of the shared key, including a leaked copy, can
  name another member's email and spend that member's allowance. Because an
  included allowance rather than prepaid credit funds a covered turn, the
  prepaid balance check, the per-key spend cap, the organization monthly
  spend cap, and the delegated-session spend cap are skipped for it. When
  the allowance check does not cover the turn, that skip ends with it:
  the turn falls back to prepaid or other authorized funding and those
  gates apply normally. Treat the per-user controls above as advisory on
  shared keys.
- **Connecting a seat.** A seat belongs to the person signed in to Weave, not
  to a key. On the hosted router, `login claude|codex` opens the Weave
  subscriptions page, which connects the seat to whoever is signed in. A
  self-hosted router refuses `login` on a shared key before provider sign-in.
  `/validate` reports `"shared": true`, and subscription management on a shared
  key returns `personal_identity_required`. Any active installation member may
  enroll without a personal key; the newest personal key, when one exists, is
  kept only as enrollment attribution.
- **Login methods.** `login claude` enrolls a one-year Claude login: one browser
  approval a year and no refresh token, but a leaked token stays valid until it
  is revoked in claude.ai. `login codex` offers a Codex access token (the
  default in an interactive terminal; `login codex token`) or ChatGPT sign-in
  (`login codex sign-in`, used without a terminal). On the hosted router both
  open the Weave subscriptions page, preselecting a method given on the
  command line. An
  access token has no refresh step, so OpenAI cannot sign it out at refresh,
  but it expires at the date its creator chose and must be replaced before
  then. ChatGPT sign-in needs no manual renewal but OpenAI can revoke it at any
  refresh. The access token's expiry is entered as a date and stored as the
  start of that day in UTC. `POST /v1/subscriptions/accounts` takes either
  `refresh_token` with `external_account_id` (Codex only), or `access_token`
  with `expires_at`; a Codex access token's workspace comes from OpenAI's
  whoami check, not the request. A Claude `refresh_token` is rejected there:
  Claude enrolls through browser sign-in, whose identity comes from
  Anthropic's token exchange, or an `access_token`, whose identity comes from
  Anthropic's profile check. Each refresh rejects a token whose Claude
  account or Codex workspace differs from the enrolled one.

## Subscription pass-through lanes

Two lanes serve the requested model verbatim on the caller's own subscription,
skipping the scorer, planner, session pin, semantic cache and billing. Both
dispatch straight to the subscription provider and record a
`router.usage_bypass` span; `decision_reason` tells them apart:
`classifier_subscription_passthrough`, then `usage_bypass`.

- **Classifier passthrough** needs no opt-in. A Claude Code classifier turn
  presenting a Claude subscription credential stays on that plan, because the
  provider bills the classifier to the plan and any substituted model would be
  router-added API spend. A spent or billable subscription falls through to
  routing.
- **Usage bypass** is the installation opt-in (`usage_bypass_enabled`). It
  engages while observed utilization of the matching Claude or Codex
  subscription stays below the threshold (default applied when unset, clamped
  to `[0, 1]`), and on cold start so the first response primes the observer.
  Once utilization crosses the threshold, routing and account selection take
  over to conserve the remaining quota. In subscription-only mode the threshold
  no longer applies and the plan serves up to exhaustion.

Both lanes share one admission check. The model must be known, primary on
Anthropic (Claude subscription) or OpenAI and covered by the Codex plan, enabled
for the request, absent from `SafetyExcludedModels`, inside the installation
allowlist, sold by the caller's product, and not struck by this session after a
failed stream. The installation's `excluded_models` and the deployment-wide
automatic exclusions are routing preferences the lanes may override; the
allowlist is a compliance boundary they must not. The bypass never serves a
spent subscription, nor one drawing billable overage while a paid lane remains.
A usage-billed Enterprise seat with paid fallback disabled (other than
linked-first) stays servable on overage, and a picked model on the caller's own
login lets the provider decide.

Before any bytes reach the client, a retryable upstream failure (rate limit,
transport error) returns the turn to routed dispatch. A subscription
model-access 404 or third-party-client 400 also reroutes, but only when a BYOK
or deployment Anthropic key can serve it. Other upstream errors are flushed
verbatim and local preparation errors surface directly. A session that switched
models strips stale thinking signatures before dispatch. Bypass turns still
persist a telemetry row (routing fields empty) with unified limit headers and
use the routed path's session key, so a session switching lanes keeps one turn
clock.

The telemetry columns `unified_limit_headers` (Claude) and `codex_limit_headers`
hold the raw limit headers of the turn's last attempt served on a subscription
OAuth credential; BYOK and deployment-key calls describe other accounts and are
never captured. Each attempt replaces both families, so a Claude attempt
followed by a Codex attempt leaves only the Codex reading; read them together
with `failover_used` and `credential_source`. A turn with no subscription
attempt leaves both columns NULL, and a marshal failure is logged rather than
failing the request.

## Paid inference authorization

Immediately before every provider inference call, the dispatch executor checks
the final credentials against credential-free admission facts retained from the
primary candidate read. OAuth suppression, API-only model sets, BYOK, gateway
bindings, and auxiliary calls cannot erase those facts. A non-OAuth call is
permitted only when no compatible authorized pool exists, or every account in
that pool has positive included-quota exhaustion evidence with an unexpired reset.
Presented direct subscriptions require the same proof. One exception is scoped
to the turn: an eligible buffered upstream 5xx observed during plan inference
marks that pool as unable to serve the turn for a bounded cooldown, and paid rescue of the same turn (the
same model or a scored sibling) is admitted while the mark is live. The mark is
not quota evidence and is never persisted to the account. Model compatibility is
catalog-based; an unrelated provider's available subscription does not block an
API-only model. Rescue eligibility never overrides the final paid-credential
funding guard: depleted credits and spend caps still prohibit Weave-funded
dispatch.

A turn whose credits are depleted or whose spend cap is reached still serves on
every customer-funded option before the 402: the caller's own plan, and the
customer's usable connected provider key in its funding-priority order
(`key_first` before the plan, `plan_first` once the plan is observed exhausted).
Weave's deployment keys never fund it, and a failed key attempt is not rescued
on them. Admission (`RequestHasCustomerFunding`) applies the same rule: a caller
with a usable connected key but no plan is flagged unfunded instead of refused,
and only a caller with neither gets the 402 at the gate. When `BYOK_FEE_RATE` is
above zero the organization cannot pay the fee, so the key no longer counts and a
key-only caller gets the 402 at the gate.

Quota-verification failures are not inference-capacity failures. Preflight
timeouts, quota-endpoint errors, and unverifiable responses retain a shared typed
cause even when normalized to a buffered 503. They never create a capacity mark
or authorize paid rescue. Internal preflight timeouts remain retryable while the
caller is live; caller cancellation remains nonretryable. Another included seat
may serve, but uncertainty alone must surface an error rather than buy capacity.

An enrollment-read error, lease contention, refresh/auth failure, model denial,
third-party refusal, generic 429, transport failure, or spent admission budget
does not prove pool quota exhaustion. These failures rotate eligible included
seats when possible, otherwise return an error without paid rescue. Generic 429s
are cooldowns, not exhausted state. Rotation retains the original upstream error
alongside the pool-unavailable classification. The guard is terminal within an
executor operation even when its underlying cause would otherwise be retryable.

Anthropic third-party refusals are classified narrowly per account and client
app. The router does not infer that all non-Claude-Code clients are incompatible
or forge provider attestation headers; a refusal cannot authorize paid rescue.
A forced Claude turn whose seats all refused the client app fails with 403.

The one exception is an admin opt-in on a single router key. A key with
`paid_fallback_on_subscription_refusal` set serves those forced turns on paid
API capacity. Anthropic's refusal applies to every subscription's plan limits,
so once any Claude seat refuses the turn's client app, the whole Claude pool,
shared seats included, counts as spent. The router leases no further seats, so a
colleague's extra usage is never spent, and seats it never leased cannot block
the paid attempt. Routed turns and every other failure keep the
rules above, and no request header can opt in. There is no admin API for the
flag; an operator sets it directly and it takes effect within the five-minute
API-key cache TTL:

```sql
UPDATE router.model_router_api_keys
SET paid_fallback_on_subscription_refusal = TRUE
WHERE id = '<api-key-id>'::uuid AND deleted_at IS NULL;
```

Enterprise-only Claude billing disables this paid-refusal opt-in. The request
remains on the Claude account or returns the provider's refusal.

Providers control extra usage through account settings and credits. Quota headers
are observations, not an atomic included-only reservation: an unobserved Claude
account or
an in-flight request can cross into provider-enabled extra usage before the router
observes it. Disable extra usage at the provider to require a strict no-extra-usage
boundary. The router never enables extra usage on the provider account. Except for the
explicit self-hosted Codex credit opt-in above, it does not use known overage as a
last-resort account, and observed paid overage is excluded from included-capacity
billing and coverage. Replay tests exercise real adapters against synthetic HTTP
upstreams without replacing their subscription capability.

Migration 0121 preserves historical registration through the enrolling key,
including soft-deleted keys. Duplicate provider/external-account identities are
quarantined together without reallocating owners or overwriting tokens. An active
physical-identity unique index prevents concurrent duplicate serving enrollment.
Ordinary owner assignment does not resolve a quarantined conflict: administrators
must deliberately reconcile duplicate identities first. The down migration keeps
quarantined rows disabled and restores the older owner-present constraint as
NOT VALID, so existing ownerless rows stay inert without reassignment while new
ownerless rows are rejected.

## Codex workspace and user identity

Codex `chatgpt_account_id` identifies the ChatGPT workspace, not its members.
The router preserves it as `external_account_id`, the `ChatGPT-Account-ID`
request header, and the encryption binding. Enrollment performs a server-side
OAuth refresh and stores the provider-returned `chatgpt_user_id` (or `user_id`)
separately as `provider_user_id`. Display names, email headers, and owner assignment
never establish this provider identity. Two verified users in one workspace are
separate seats; the same user/workspace cannot be enrolled for another owner,
even when its existing row is disabled. Refresh rejects a changed or missing
verified user or workspace before publishing credentials.

Migration 0122 disables historical Codex rows until their provider user is
verified. To recover an assigned row, use that owner's verified personal routing
key and run `npx @weave-os/router login codex` with a fresh provider login. The
verified reconnect updates that owner's legacy row, retaining its ID and workspace
binding, and leaves other owners' rows untouched. An unresolved row cannot be
restored with Enable. Unassigned rows require administrator assignment before
reconnect; assignment alone does not enable them. Reconnect restores registration,
but quota, cooldown, and model eligibility checks still apply to serving.
OAuth exchange can rotate the refresh token even if persistence fails; repeat a
fresh provider login after a failed enrollment rather than reusing an old token.

Rollback disables Codex rows before restoring workspace-only indices. If one
owner has enrolled multiple provider users in the same workspace, the old unique
index cannot represent them: rollback fails transactionally until an operator
reconciles those registrations. It never chooses a seat, deletes credentials, or
reassigns ownership automatically.

### Enabling Codex subscription credits locally

Add `ROUTER_CODEX_ALLOW_EXTRA_CREDITS=true` to the server environment (for the
standard Docker Compose setup, `.env.local` is loaded through `env_file`). Recreate
only the `server` service using your existing Compose files and project name;
restarting an existing container does not reload its environment. No harness
settings or provider API keys change. Set it back to `false` and recreate the
server to restore included-only admission. The startup log reports the effective
`allow_extra_credits` value.

Existing authentication failures and durable account cooldowns are preserved;
enabling credits does not clear a previously recorded cooldown. Wait for its
expiry or use the existing account-management flow after resolving the provider
rejection. Included-quota observations alone no longer suppress an opted-in
Codex account: every admitted attempt verifies fresh quota/credit metadata.
Configure the spending allowance with OpenAI; this switch is spending consent,
not a router-enforced monetary cap. No inference is needed to test the option;
regression tests use synthetic quota responses and a local provider server.

### Seat-scoped refresh and early-refresh canaries

The internal control-plane API accepts
`POST /internal/v1/subscription-accounts/:subscriberID/:accountID/refresh`.
It requires `X-Weave-Internal-Token`, like the existing internal subscription
management routes. The subscriber must directly own the account; access through
an installation's shared pool does not authorize manual refresh. Disabled seats and credential cooldowns remain unavailable. A maintenance
refresh may renew a quota-exhausted seat, but it never clears that quota state
or makes the seat available for inference. Refresh cannot reconnect a revoked
login.

The operation refreshes an otherwise valid credential through the ordinary
cross-replica lease, heartbeat, identity check and atomic version-fenced token
save. Concurrent callers that observed the same generation adopt the published
replacement. The JSON response contains the account ID, provider, token refresh
version, last successful refresh timestamp, reported access-token expiry and next refresh time. It never returns
tokens. Manual failures return an error without replacing quota or credential health;
ordinary serving continues to own credential-health decisions.

Keep-warm runs whenever subscription pools are enabled: each replica sweeps
about every 15 minutes (jittered ±25%). A sweep refreshes up
to 10 enabled Claude and Codex seats, in random order and 2 seconds apart, whose last
successful refresh is older than `ROUTER_SUBSCRIPTION_KEEP_WARM_MAX_AGE` (default
`168h`, minimum `1h`), whether or not the seat is in use. Rows without
`token_refreshed_at` count as due. Exhausted seats are included; cooling-down,
leased, reconnect-required and disabled seats are skipped. Each seat goes through the
manual refresh path: the cross-replica refresh-holder lease, heartbeat, identity
check and version-fenced token save still apply, so a sweep and a request-path
refresh never both exchange the same generation. The exchange runs on a context
detached from the sweep, bounded by the lease TTL, so a rotated token is always
saved. A failed sweep refresh never strikes the seat; ordinary serving still owns
credential health.

Early refresh is off by default. To select a canary, set both
`ROUTER_SUBSCRIPTION_EARLY_REFRESH_ACCOUNT_IDS` to explicit subscription-account
UUIDs and `ROUTER_SUBSCRIPTION_EARLY_REFRESH_MAX_AGE` to a Go duration such as
`144h`. When subscription pools are enabled, invalid or incomplete configuration fails
startup. There is no wildcard
or organization-wide default. The policy only applies to listed Codex seats.

For an enrolled seat, the runtime refreshes on use before the earlier of the
provider's reported expiry and the last successful refresh time plus the configured
age. The nullable `token_refreshed_at` column is published atomically with each
credential generation. For existing rows without that metadata, the access token's
`iat` supplies the initial age.
The fallback JWT timestamp only shortens caching; it grants no authorization. Missing or
unparseable issuance metadata leaves the existing expiry behavior in place.
An idle seat is not refreshed by a background scheduler. A transient early
refresh failure retains genuinely unexpired access and retries after a short
local backoff; terminal issuer rejections retain the existing credential-health
handling.

Migration `0152_subscription-token-refreshed-at` must run before the new worker
queries the column; deploy the schema before the binary. No historical timestamps
are fabricated or backfilled. Roll back the binary before dropping the column.

Successful refresh logs contain account/provider, typed reason (`access_expiry`,
`credential_age`, or `manual`), issuance and refresh timestamps, resulting token
version, reported expiry, next refresh time and whether a lease was taken over.
No token material is logged. Use these fields to distinguish a renewed rolling
lifetime from a hard session cutoff. A six-day canary is an experiment based on
observed incidents, not a claim about OpenAI's session policy. Keep rollout scoped
until real provider behavior across the suspected boundary is observed.

The canary is owned by the Credential Brokerage maintainers. After it crosses the
observed weekly boundary, decide between promotion and removal; disable the
controls sooner if refresh failures increase or the issuer enforces a hard
session cutoff. JWT issuance only schedules a refresh; it never grants
authorization.
