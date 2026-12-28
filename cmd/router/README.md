# cmd/router

The composition root: the only package that constructs concrete adapters
(`internal/postgres`, provider clients, Pub/Sub, OpenTelemetry) and wires them
into `auth.Service` and `proxy.Service`. Operator-facing variables are listed in
[docs/CONFIGURATION.md](../../docs/CONFIGURATION.md).

## Wiring invariants

- **Telemetry before clients.** `apm.Init` runs before any HTTP client is built so
  OpenTelemetry transports capture the configured providers and propagator.
- **Schema preference.** Every pooled connection sets `search_path` to
  `router, public` in `AfterConnect`, so unqualified names resolve to `router`
  first even when `DATABASE_URL` omits `?search_path=router`. It is not an
  isolation boundary: names missing from `router` and qualified `public.*`
  references still reach `public`.
- **Small pool.** The pool defaults to 1–6 connections; the API-key cache and the
  in-process LRUs absorb most reads. Sustained pool wait above ~1 ms with session
  pinning on is the signal to move pin traffic off Postgres, not to grow the pool.
  Budget `ROUTER_DB_MAX_CONNS × peak replicas` across overlapping revisions,
  leaving room for migrations, operators, and other applications. Compare pool
  acquisition wait, rows persisted per second, queue depth, and rejected/failed
  rows under the same burst before raising the limits.
- **Telemetry writes.** One worker pipelines up to 50 request and attempt inserts
  per transaction, flushing every 200 ms or when the batch fills. The
  queue admits 128 additional rows, reserving the last 32 slots for requests and
  capping one installation at half the queue. A full or closed queue rejects new
  writes; canceling a waiter does not discard an accepted row.
  Attempts return after admission; background request writers receive the commit
  result. Billing writes remain independent. A flush has a 1.5 s budget. Confirmed
  data/constraint failures retry each row in its own statement, so a bad row
  cannot roll back healthy rows and only the failing row is dropped; the worst
  case is one extra statement per row and only on a failing flush. Rows still
  pending when the 1.5 s flush deadline expires fail with the deadline error.
  Uncertain commits are never replayed. Each batch send gets its own span, and failed
  attempt writes log the operation ID and attempt index.
  Shutdown drains accepted rows for up to 1.5 seconds before
  canceling outstanding writes and closing the pool.
- **Startup ping.** pgxpool connects lazily, so boot pings once; a failure keeps
  `/startupz` unsuccessful until the database recovers instead of making the first
  request build the pool inside its own budget.
- **Readiness.** `/readyz` requires Postgres, the HMM policy snapshot when one is
  wired, and a routable deployment default strategy, so a revision whose default
  would 503 every request never passes its startup probe.
- **Managed serving.** The deployment default of a managed worker must be one of
  `managedServingStrategies`; workers admitted to `policyregistry.TargetInternal`
  additionally register the beta and Qwen HMM strategies. Any serving variable
  requires an explicit fleet target, and a stamped managed revision refuses to
  boot without fleet admission.
- **Encryption.** An absent `EXTERNAL_KEY_ENCRYPTION_KEY` selects the no-op
  encryptor (self-hosted/local only); a malformed keyset fails boot.
- **Billing.** Managed mode wires billing by default. The boot schema check
  retries a transient database error, then refuses to boot if the idempotency
  schema is still unverifiable or migration 0182 is missing; it never serves
  billed turns it cannot debit. Managed without billing tables is BYOK-only so a
  wiring failure never spends platform keys; self-hosted is never BYOK-only.
- **Credential surfaces.** `deploymentEligible` holds only providers with a real
  deployment key. Client-auth passthrough providers (Anthropic `x-api-key`/OAuth,
  OpenAI plan auth) are kept in a separate set admitted only when the request
  arrives on that provider's own surface; merging the sets would forward one
  vendor's credential to another vendor.
- **Provider families.** Every registered provider must have a
  `ProviderFamilies` entry; boot panics otherwise, instead of 502ing every request
  for a provider that looks enabled.
- **Hard pins.** The boot-time hard pin seeds title, classifier, probe and
  sub-agent targets. The per-request hard-pin resolver applies `excluded_models`
  (the hard-pin tier bypasses the scorer) and is not wired when
  `ROUTER_HARD_PIN_MODEL` is set: an operator override is never rewritten.
- **Nil interfaces.** Optional collaborators (telemetry emitter, handover
  summarizer, routers) are declared with their interface type and assigned only
  when configured, so callers' `== nil` checks see a true nil rather than a typed
  nil pointer.
- **Background work.** Long-running goroutines start through `safeGo`, which
  recovers and logs a panic instead of crashing the process. Pin and turn-clock
  sweeps run hourly on a background context so an idempotent sweep keeps draining
  during shutdown.
- **HTTP server.** No server-wide `ReadTimeout`/`WriteTimeout` (they would cut
  streams); non-streaming routes carry per-route timeouts.
- **Shutdown budget.** Cloud Run allows 10 s between SIGTERM and SIGKILL: server
  shutdown 5 s, database telemetry drain 1.5 s, emitter flush 1.5 s and APM
  flush 1.5 s leave ~0.5 s of slack. A `ListenAndServe` failure flushes APM
  itself because it bypasses that path.
- **Flag registry.** Boot publishes the compiled-in flag registry with the
  defaults this process resolved, best effort; nothing on the request path reads
  it.
- **Entra token source.** The client that posts a decrypted BYOK
  `client_secret` never follows redirects.
