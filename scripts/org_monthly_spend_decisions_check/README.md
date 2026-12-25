# org_monthly_spend_decisions_check

Exercises the org monthly-spend decision log against a live Postgres: records an
admitted and a refused decision through the real recorder, then reads them back
through the export service, asserting both outcomes round-trip with their
pre-dispatch counters intact.

This log is the tuning dataset for the admission gate's per-request cost bound:
every capped-org admission decision is recorded so an offline job can replay
them under a candidate bound or estimate equation. Each row keeps the request's
estimated cost (`bound_usd_micros`) separate from what was actually reserved
(`unit_usd_micros`, 0 on a refusal) and from the settled spend, outstanding
reservations and headroom observed before the decision, so a refused request —
whose real cost is never observed — is still usable as a counterfactual.

The check also asserts the accounting month survives a UTC rollover: a decision
is stamped with the previous month and written now, so an insert that derived its
month from write-time `NOW()` would misfile it into the current month. The write
is asynchronous, so a decision admitted on the last day of a month can land after
the rollover.

No-op unless `ROUTER_TEST_DATABASE_URL` is set; run against a disposable local
database with migrations applied (through 0184).

```bash
ROUTER_TEST_DATABASE_URL="postgres://router:router@localhost:5433/router?sslmode=disable&search_path=router" \
  go run ./scripts/org_monthly_spend_decisions_check
```
