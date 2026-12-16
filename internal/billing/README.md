# internal/billing

The inner-ring credit-billing domain for the managed router: preflight balance
and spend-cap checks, override resolution, and atomic debit-with-ledger. It is
pure orchestration over the `Repo` port; the Postgres adapter is
`internal/postgres/billing_repo.go` and the autopay signaller is a Pub/Sub
adapter in `internal/pubsub`, both wired by `cmd/router`.

## Funding owners

Money lives in typed prepaid books keyed by `Owner`: an organization's balance
and an isolated internal test book. A kind
with no registered book fails closed with `ErrOwnerKindUnsupported`, meaning
"this owner cannot pay here", never a fall back to another owner's funds.
`NewService` binds only the organization book; `WithInternalTestPrepaid` opts
the test book in. `prepaid_test.go` and
`test_budget_test.go` pin the isolation.

## Preflight gates

- A balance at or below `MinBalanceMicros` (zero) blocks new requests with 402;
  debits already in flight still settle below it, matching provider prepaid
  semantics
  (`TestWithBalanceCheck_ProductionThresholdBlocksAtZeroAndAdmitsOneMicro`).
- A missing balance row (`ErrBalanceRowMissing`) gets the same 402 as a depleted
  balance, with a distinct operator log line; the organization needs a backfill.
- Spend caps (API key lifetime, delegated session/task, engineer and organization
  UTC-month) are read fresh from storage, bypassing the auth cache, so a cap is
  never judged against a stale cached spend. They are preflight checks, not a
  hard guarantee: spend is recorded after the turn serves, so requests already in
  flight when a cap is nearly reached can together exceed it. A read failure fails closed
  with 503 (`ErrSpendLimitCheckUnavailable`); a key deleted mid-request has no cap
  to enforce.
- `CheckUserMonthlySpendLimit` decides the engineer UTC-month cap. The effective
  cap is the base limit (per-user override, else org default) plus this UTC
  month's approved grants in `model_router_user_spend_grants`; an uncapped user
  stays uncapped and grants never carry into the next month. A reached cap
  serves subscription-only when the caller's subscription covers the route and
  refuses with 402 (`ErrUserMonthlySpendLimitReached`) otherwise. The caller
  supplies the coverage check, so billing never reads credentials.

## Subscription-only reasons

A gate that bars paid capacity marks the request with a `SubscriptionOnlyReason`.
Every reason is served the same way, on the caller's own subscription or (for
depleted credits and reached caps) their own provider key, with no Weave-funded
failover and no inference debit. The reason only decides what a refused turn
says (top-up CTA for depleted credits, a cap notice for a reached cap) and which
marker a served turn carries. The reason is a required argument so a new gate
must decide what the caller is told. A recorded reason is never downgraded:
depleted credits outrank a reached cap, which outranks a linked-first
preference. `ReleaseLinkedFirst` lets a linked-first turn fall through to the
organization balance it was already admitted against. Each reason maps to a
`subscriptionlane.State`, and the `subscriptionlane` transition table enforces
this precedence; `subscription_only_reason_test.go` and
`subscription_only_matrix_test.go` pin it.

## Debits

`DebitForInference` writes one ledger row at cost; margin is collected at
top-up by the backend. Every row records the notional cost as a shadow trail.

| Turn | Inference row delta | Extra row |
| --- | --- | --- |
| Billing override or subscription-served | 0 | none |
| BYOK (customer's own provider key) | 0 | `byok_fee` at the configured rate, rounded half up to the micro; none when the rate is zero or the organization could not pay (depleted credits, reached cap) |
| Individual allowance or subscriber prepaid | never touches the organization book | none |
| Everything else | minus the notional cost | none |

Override and subscription outrank BYOK. An override debit returns the unchanged
balance. Ledger `entry_type` values must stay in the
`router.organization_credit_ledger` CHECK constraint
(`TestLedgerEntryTypesMatchTheLatestCheckConstraint`). A billable turn whose
model has no catalog pricing logs a warning because it is about to debit zero.

### Idempotent debit retries

A served turn bills exactly once even when the first debit commits but reports
an error (for example, the 5s deadline fires while the transaction is
committing). The proxy passes the billed action's stable request ID as
`DebitInferenceParams.IdempotencyKey`; `DebitOrgCredits` inserts the inference
ledger row first on a partial unique index over
`(organization_id, idempotency_key, entry_type)`, and only moves the balance,
spend counters, and fee row when that insert admitted a new row. A retry that
loses the insert race reports the committed balance and changes nothing.

`fireBilling` retries transient failures up to `billingDebitAttempts` times
within its existing 5s budget. Only errors wrapping `ErrPrepaidDebitFailed` are
retried; permanent admission failures (`ErrBalanceRowMissing`, `ErrInvalidOwner`,
`ErrOwnerKindUnsupported`), subscriber-settlement failures, and debits that
fail after the allowance already settled (`ErrAllowanceSettledBeforeDebit`) are
not. Internal-test funding books do not honour `IdempotencyKey`, so their
debits are never retried. A replayed debit (`ErrDebitReplayed`) is treated as
success for accounting but does not re-signal the autopay threshold crossing.

On a keyed inference write error other than a missing balance, the PostgreSQL
adapter also records the frozen charge in `router.pending_inference_debits`
with an independent 1.5s database budget. The first failed attempt schedules
recovery after 30 seconds. Managed workers poll every ten seconds, leasing up
to 32 entries per tick, one at a time. A one-minute lease allows a restart
after a crash. The worker replays the original ledger parameters and UTC spend
month, including any fee and spend attribution, without repeating an allowance
settlement. It removes the entry after a successful write or confirmed replay.
An inline success after a failure therefore leaves a harmless queued replay.
A database outage that also prevents the queue write can still leave only
the failure log and any separately persisted telemetry.

If every inline attempt fails, the turn's telemetry row records
`accounting_outcome = unbilled` so served-but-unbilled turns are queryable
instead of existing only as a log line. A turn whose
subscriber allowance already meters it — settled before the ledger write, or a
hold whose finalization failed — records `accounting_outcome = allowance_settled`
instead; it was charged to the allowance, but its zero-delta ledger row may be
missing. Auxiliary
handover-summary rows carry the same marker on their own telemetry row.
Successful turns leave the column NULL, as before. If the process could not
reach Postgres after a commit, the debit may still have landed; reconcile an
`unbilled` turn by joining its request id to
`organization_credit_ledger.router_request_id`, and an `allowance_settled` turn
against both `router.subscriber_allowance_actions.router_request_id` and the
ledger.

## Autopay

After a debit that moves the balance, the service signals a recharge once, on
the debit that crosses from at-or-above the owner's autopay threshold to below
it. A config read failure is logged and dropped because the debit already
committed and the control plane's reconciliation sweep backstops a missed
signal. Without a notifier (self-hosted, or the topic unset) the check is off.
