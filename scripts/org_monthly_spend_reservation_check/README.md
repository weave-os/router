# org_monthly_spend_reservation_check

Proves, against a live Postgres, that the org monthly-spend reservation claim
(`ReserveOrgMonthlySpend` in `db/queries/spend_limits.sql`) serializes concurrent
admissions. Admission claims a per-request cost bound in one locked transaction,
so with a $1 monthly cap and a $0.30 bound, 200 concurrent claims hold only the
three fully funded reservations: each of the first three claims $0.30, and every
claim that could only be funded by clamping into the leftover headroom is
refused while another reservation is outstanding. Closing the check-then-act
TOCTOU that let every concurrent request pass the same pre-debit total (issue
#793).

Also checks that a refused claim holds nothing, that releasing a hold returns
the headroom, and that an org with no cap claims nothing. It seeds and reads its
own rows through the `postgres` fixture, so no SQL lives in the script.

No-op unless `ROUTER_TEST_DATABASE_URL` is set. Because it writes cap and
reservation rows, it refuses any non-loopback host before opening the pool: run
it against a disposable local database that has the migrations applied (through
0183).

```bash
ROUTER_TEST_DATABASE_URL="postgres://router:router@localhost:5433/router?sslmode=disable&search_path=router" \
  go run ./scripts/org_monthly_spend_reservation_check
```
