# upsert_external_key_race_check

Races two concurrent `UpsertExternalAPIKey` calls for the same installation and
provider, releasing both together at the start of their replacement
transactions. Both calls must succeed, and exactly one BYOK key must remain
active. No-op unless
`ROUTER_TEST_DATABASE_URL` is set; use a disposable local database.

```bash
ROUTER_TEST_DATABASE_URL="postgres://router:router@localhost:5433/router?search_path=router" \
  go run ./scripts/upsert_external_key_race_check
```
