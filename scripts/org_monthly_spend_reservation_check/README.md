# org_monthly_spend_reservation_check

Proves, against a live Postgres, that the org monthly-spend reservation claim
(`ReserveOrgMonthlySpend` in `db/queries/spend_limits.sql`) serializes concurrent
admissions. Admission claims a per-request cost bound clamped to the remaining
headroom in one locked transaction, so with a $1 monthly cap and a $0.30 bound,
200 concurrent claims hold at most the full cap: the first three claim $0.30
each, a fourth claims the $0.10 remainder, and the rest are refused. Closing the
check-then-act TOCTOU that let every concurrent request pass the same pre-debit
total (issue #793).

Also checks that a refused claim holds nothing, that releasing a hold returns
the headroom, and that an org with no cap claims nothing. It seeds and reads its
own rows through the `postgres` fixture, so no SQL lives in the script.

No-op unless `ROUTER_TEST_DATABASE_URL` is set. Because it writes cap and
reservation rows, it refuses any non-loopback host before opening the pool: run
it against a disposable local database that has the migrations applied (through
0181).

```bash
ROUTER_TEST_DATABASE_URL="postgres://router:router@localhost:5433/router?sslmode=disable&search_path=router" \
  go run ./scripts/org_monthly_spend_reservation_check
```
