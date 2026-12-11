# org_monthly_spend_decisions_check

Exercises the org monthly-spend decision log against a live Postgres: records an
admitted and a refused decision through the real recorder, then reads them back
through the export service, asserting both outcomes round-trip with their
pre-dispatch counters intact.

This log is the tuning dataset for the admission gate's per-request cost bound:
every capped-org admission decision is recorded so an offline job can replay
them under a candidate bound or estimate equation.
No-op unless `ROUTER_TEST_DATABASE_URL` is set; run against a disposable local
database with migrations applied (through 0182).

```bash
ROUTER_TEST_DATABASE_URL="postgres://router:router@localhost:5433/router?sslmode=disable&search_path=router" \
  go run ./scripts/org_monthly_spend_decisions_check
```
