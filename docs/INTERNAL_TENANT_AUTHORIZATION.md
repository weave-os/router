Created: 2026-12-11
Last edited: 2026-12-11

# Internal caller tenant authorization

The `/internal/v1` control-plane endpoints are authenticated and authorized by
two distinct steps. A shared secret authenticates the control plane; a
credential-bound scope decides which tenant an authenticated caller may act
for. Request-supplied `installation_id`, `subscriberID`, `organization_id`,
`key_id` and `kid` values identify *resources*, never caller authority.

## Caller contract

An internal caller is one of:

- **Tenant-scoped** — bound in configuration to an `installation_id` and, where
  the endpoint uses them, a `subscriber_id` and/or `organization_id`. It can
  act only on identifiers that match its own binding. An empty or missing
  identifier is always rejected; it never means "all tenants".
- **Administrative** — an explicitly configured credential used for genuinely
  deployment-wide operations (test plans, inference policies, upstream gateway
  issuers and keys, task-domain preview, worker validation, and the
  all-installations escalation views).

The authenticated caller is placed on the request context by the internal auth
middleware. Handlers and services read that context; they never promote a
request field to caller identity. A tenant-scoped credential is rejected from
administrative routes, and an administrative credential is the only way to use
an all-installations read mode.

## Configuration

Configure callers with `ROUTER_INTERNAL_CALLERS`, a JSON object:

```json
{
  "scoped": [
    {
      "name": "tenant-a",
      "token": "<secret>",
      "installation_id": "11111111-1111-1111-1111-111111111111",
      "subscriber_id": "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
      "organization_id": "org-tenant-a"
    }
  ],
  "admin": [
    {"name": "control-plane-admin", "token": "<different secret>"}
  ]
}
```

Installation and subscriber identifiers must be UUIDs. Unknown JSON fields,
duplicate tokens, empty tokens, a scoped caller without any tenant identifier,
or an administrative caller carrying tenant identifiers all fail at startup.

## Migrating from the legacy shared token

`ROUTER_INTERNAL_SERVICE_TOKEN` is still accepted, but **only** when it is
explicitly bound to one installation with
`ROUTER_INTERNAL_SCOPE_INSTALLATION_ID`. Setting the token without that binding
fails closed at startup rather than silently granting cross-tenant authority.
The legacy credential becomes a tenant-scoped caller for that installation; it
is never administrative.

A single-tenant self-hosted deployment can therefore keep its existing token
and add one environment variable. A multi-tenant deployment should issue one
scoped credential per installation and keep a separate administrative
credential only for the global operations listed above. Rotate credentials by
adding the new token alongside the old one, switching callers, then removing
the old token.

`ROUTER_INTERNAL_SERVICE_TOKEN` still controls whether the internal routes are
mounted and whether a self-hosted dashboard is disabled; see
[`CONFIGURATION.md`](CONFIGURATION.md).
