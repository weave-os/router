# Self-hosted router

This guide covers two self-hosted installs:

- **[Standalone](#standalone-install-from-the-release-bundle)**: a public
  release bundle that runs the router, its own Postgres and a Pub/Sub emulator
  with Docker Compose. It needs no Weave app and no cloud account.
- **[Linked to a self-hosted Weave app](#linked-to-a-self-hosted-weave-app)**:
  the router shares a Weave app's Postgres and Pub/Sub emulator.

> **The standalone bundle does not provide intelligent routing, and it is not
> the managed router.** Its classifier is a local stub fixture named for
> staging. `ROUTER_DEFAULT_STRATEGY` is fixed to `hmm_embedding`, and the stub
> always returns `low`, so every turn lands in the same routing group. The
> bundle gives you the router's API surface, dashboard and key management, not
> model selection that adapts to the request.

## Standalone: install from the release bundle

A tag-only workflow publishes each standalone release for tags that match
`selfhosted-vMAJOR.MINOR.PATCH`. A release contains:

- the GitHub Release asset `router-standalone-selfhosted-vX.Y.Z.tar.gz` and its
  checksum, `router-standalone-selfhosted-vX.Y.Z.tar.gz.sha256`;
- three multi-arch (`linux/amd64`, `linux/arm64`) images on GHCR:
  `ghcr.io/weave-os/router-standalone`, `ghcr.io/weave-os/router-standalone-migrate`
  and `ghcr.io/weave-os/router-standalone-classifier`.

The tarball unpacks to `router-standalone-selfhosted-vX.Y.Z/` and holds the
Compose file with every image pinned by digest (`docker-compose.yml`),
`.env.example`, `pubsub.sh` (the Pub/Sub emulator entrypoint the Compose file
mounts), `manifest.json` and a read-only `registry/` directory. The
manifest records the release tag, the source revision, the router schema
version and the pinned image references.

You need Docker with Compose v2 on a host that can pull anonymously from GHCR,
`openssl` and `jq`.

### 1. Verify and unpack

Set `VERSION` to the release you chose on the repository's Releases page
(`X.Y.Z`, without the `selfhosted-v` prefix), then download both assets into an
empty directory:

```bash
VERSION=X.Y.Z   # a published selfhosted-v release
sha256sum -c "router-standalone-selfhosted-v${VERSION}.tar.gz.sha256"
tar -xzf "router-standalone-selfhosted-v${VERSION}.tar.gz"
cd "router-standalone-selfhosted-v${VERSION}"
```

On macOS use `shasum -a 256 -c` in place of `sha256sum -c`. Don't continue if
the check fails. Use the files exactly as released; the Compose file's digests
are part of the release.

### 2. Configure `.env`

Copy `.env.example` to `.env` beside `docker-compose.yml` and keep it private.
Compose refuses to start until these three values are set:

- `ROUTER_POSTGRES_PASSWORD` and `ROUTER_ADMIN_PASSWORD`: distinct random
  values, for example `openssl rand -hex 32`. The database URL carries no
  password, so there is nothing to URL-encode.
- `EXTERNAL_KEY_ENCRYPTION_KEY`: a one-line Tink AES-256-GCM JSON keyset that
  encrypts stored provider keys. Generate one and paste it into `.env`:

  ```bash
  key=$( { printf '\032\040'; openssl rand 32; } | openssl base64 -A )
  jq -cn --arg key "$key" '{primaryKeyId:1,key:[{keyData:{typeUrl:"type.googleapis.com/google.crypto.tink.AesGcmKey",value:$key,keyMaterialType:"SYMMETRIC"},status:"ENABLED",keyId:1,outputPrefixType:"TINK"}]}'
  ```

  Back this key up with the database and never regenerate it during an
  upgrade: stored provider keys can't be decrypted without it.

Provider keys (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY` and the others in the
template) are optional. They aren't needed to start the router or to create a
router key. Set the ones you want the router to use for upstream calls. The
stub classifier needs no API credentials.

Nothing else is required. There is no external Docker network to create, and
no Google Cloud Pub/Sub project or credentials: Pub/Sub is the bundled
emulator. The router listens on `127.0.0.1:${ROUTER_PORT}` (default `8080`)
because `ROUTER_BIND_ADDRESS` defaults to `127.0.0.1`. To reach it from other
hosts, put a TLS proxy in front of it rather than widening the bind address.
Leave `ROUTER_COOKIE_INSECURE=false` behind TLS; `true` is only for a plain-HTTP
loopback install.

### 3. Start

```bash
docker compose up -d
```

The first start runs `migrate` once. It creates the `router` schema and
applies the release's migrations, and the router starts only after that
succeeds. The `migrate` container exits when it finishes, which is expected.
Postgres must provide the `btree_gist` extension, which a router migration
installs in the `router` schema. The bundled Postgres image provides it, and
`migrate` stops with a clear message if it is missing or installed in another
schema.

### 4. Verify

```bash
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version
jq .router_schema_version manifest.json
```

`router_schema_version` from `/v1/version` should equal the manifest's value.

### 5. Create the first key

There is no seed step. Open `http://127.0.0.1:8080/ui` on the loopback port,
sign in with `ROUTER_ADMIN_PASSWORD`, and create the first key under
**Settings → Router API keys → Create key**. Copy the token when it is shown;
it is displayed once.

Remember what you're running: every request through this key is classified by
the stub, so all turns land in one routing group. Use the bundle to confirm that
the router, dashboard, keys and your provider credentials work, not to evaluate
how the router would route your traffic.

### 6. Send a request

Put the key in `ROUTER_KEY` and call the Messages API. Both router-key headers
are valid on `/v1/messages`: send `x-api-key` or `Authorization: Bearer`, not
both.

```bash
curl --fail-with-body http://127.0.0.1:8080/v1/messages \
  -H "x-api-key: ${ROUTER_KEY}" \
  -H 'anthropic-version: 2023-06-01' \
  -H 'content-type: application/json' \
  -d '{"model":"weave-auto","max_tokens":4096,"messages":[{"role":"user","content":"Reply with the word ready."}]}'

# Equivalent authentication:
#   -H "Authorization: Bearer ${ROUTER_KEY}"
```

A completion needs an upstream provider credential: one set in `.env`, or one
your client supplies. The fixture routes every turn to a single OpenAI arm,
`openai/gpt-5.6-sol`, so the request is only served when the router key is
eligible for that arm and an OpenAI credential is available. A key that isn't
eligible for it won't be served, however the request is phrased. If the reply is empty, reports an empty completion or
stops at `max_tokens`, retry with a larger `max_tokens`: a reasoning model can
spend a small output budget before it emits visible text. If it persists,
check `docker compose logs router`.

### Upgrade and restore

Upgrades are forward-only. Run them in the same Compose project and with the
same Postgres volume; the bundle's Compose project is named `router-standalone`,
so unpack each release anywhere and keep using the same volume.

1. Stop the router: `docker compose stop router`.
2. Back up the Postgres volume (`router-standalone_router_postgres_data`) and
   keep `.env`, including `EXTERNAL_KEY_ENCRYPTION_KEY`, with it. For example,
   with Postgres stopped:

   ```bash
   docker compose stop postgres
   docker run --rm -v router-standalone_router_postgres_data:/data:ro -v "$PWD":/backup \
     docker.io/library/alpine tar -czf /backup/router-postgres-backup.tar.gz -C /data .
   ```

3. Unpack and verify the new release as above, reuse your `.env`, and run
   `docker compose up -d` from the new directory.

`migrate` refuses a dirty `router.schema_migrations` row and a database schema
newer than the release's, and it won't adopt a database with existing router
tables but no migration version. It never migrates down, and an older release's
images are not supported against a newer schema.

Rolling back means restoring the pre-upgrade backup: stop the stack, restore
the volume, and start the matching earlier release with the `.env` from that
time. Anything written after the backup is lost.

The linked install below follows the Weave app's compose template and is not
upgraded with this bundle.

## Linked to a self-hosted Weave app

When the Weave app runs on the same host, it manages the router's keys, models
and policy, and router calls appear in Weave's reports. The router then uses
Weave's Postgres, as `router-user` with `search_path=router`, and Weave's Pub/Sub
emulator. The two apps share the `weave-router-link` Docker network, which the
Weave app creates.

1. Deploy or upgrade the Weave app with the router link enabled first.
2. In this app's `.env`:
   - Set `COMPOSE_PROFILES=` (empty), so the bundled Postgres and emulator don't start.
   - Leave `ROUTER_UI_ENABLED` unset. A self-hosted router with
     `ROUTER_INTERNAL_SERVICE_TOKEN` set turns `/ui` and `/admin/v1` off, so
     Weave is the only UI; `/v1/*`, `/internal/v1/*`, health and `/v1/version`
     stay mounted. Set it to `true` or `false` to override.
   - Set `DATABASE_URL=postgres://router-user:<ROUTER_POSTGRES_PASSWORD>@postgres:5432/<weave database>?sslmode=disable`.
   - Set `PUBSUB_EMULATOR_HOST` to the Weave emulator, for example
     `pubsub-emulator:8085`, and `PUBSUB_PROJECT_ID` to the Weave app's emulator
     project.
   - Copy `ROUTER_INTERNAL_SERVICE_TOKEN` from the Weave app's
     `WEAVE_ROUTER_INTERNAL_TOKEN`.
   - Copy `EXTERNAL_KEY_ENCRYPTION_KEY` from the Weave app's value.
   - Set `OTEL_EXPORTER_OTLP_ENDPOINT` to Weave's `/api/ingest`, and
     `OTEL_EXPORTER_OTLP_HEADERS=x-router-token=<ROUTER_INGEST_TOKEN>`.
3. Run `docker compose up -d`.

**The router app owns router-schema migrations.** Its `migrate` container
migrates the `router` schema forward to this release in both modes. The Weave
app migrates that schema only up to the floor its own migrations need, and
skips that step when the schema is already at or past that floor. A dirty
`router.schema_migrations` row stops both sides; neither forces a version.
Weave reads `router_schema_version` from `/v1/version` and refuses router
writes when the version is outside the range it supports.

Moving an existing standalone router database into a linked install isn't
supported.

## Source and development paths

These paths build or exercise the router from a source checkout. They are not
the release bundle.

- [`deploy/selfhosted/docker-compose.yml`](../deploy/selfhosted/docker-compose.yml)
  and its [environment template](../deploy/selfhosted/.env.example) are the
  linked install's compose inputs. Their release values are blank.
- `deploy/selfhosted/standalone/` holds the sources the release workflow
  packages into the standalone bundle: the Compose template, `package.py`,
  the classifier stub and `smoke.sh`.
- The repository root `docker-compose.yml` is a local-development stack with a
  stub classifier and fixed credentials. Don't deploy it.

## Maintainer note: publishing a release

Pushing a `selfhosted-vMAJOR.MINOR.PATCH` tag on a commit reachable from `main`
runs the release workflow. It refuses to replace an existing release. Before the
first asset release, an owner must set all three GHCR packages
(`router-standalone`, `router-standalone-migrate` and
`router-standalone-classifier`) to public. The workflow's anonymous-pull check
fails otherwise; make the packages public and rerun it.
