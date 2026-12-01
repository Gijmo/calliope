# Operations

## Deploy path

Flux manifest: `prime/star-calliope.yaml` in the `flux` repo (ServiceAccount, Deployment, Service, and the `calliope-tag-seed` ExternalSecret). The image is built by the door's lanes on the push to `main`; the Dockerfile only copies the prebuilt `release/server.js` bundle onto the fleet bun base. There is no deploy workflow in this repo.

The pod runs non-root (uid 65532), with a read-only root filesystem, all capabilities dropped, requests `10m` CPU and `152Mi`, limit `384Mi` memory.

## Configuration

Set by flux; unlisted variables use their defaults.

| Variable | Meaning |
| :--- | :--- |
| `STELLAR_REST_PLAINTEXT_PORT` | the REST door port (`8207`); the process refuses to start without it |
| `DATABASE_URL` | the sovereign store DSN (without a password in svid mode) |
| `STELLAR_DB_AUTH` | `svid` presents the pod's SPIFFE SVID as the DB credential |
| `CALLIOPE_MCP_BACKEND` | `pg`, `hades`, `urania` or `fixture`; unset picks `pg` when `DATABASE_URL` is set |
| `CALLIOPE_CHAOS_REST_URL`, `CALLIOPE_CHAOS_URL` | the chaos endpoints |
| `CALLIOPE_THEMIS_REST_URL`, `CALLIOPE_THEMIS_URL` | the themis endpoints for `admit` |
| `CALLIOPE_DIRECT_CAPTURE` | exactly `on` sends graph writes as one chaos `capture`; anything else uses themis `admit` |
| `CALLIOPE_EROS_URL` | the eros endpoint behind `search` |
| `CALLIOPE_ACT_JWKS_URL`, `STELLAR_KAIROS_JWKS_URL`, `CALLIOPE_ACT_ISSUER`, `CALLIOPE_ACT_TRUST_DOMAIN` | act-assertion verification |
| `CALLIOPE_CONSCIOUSNESS_EMIT` | `0` turns note-event publishing off |
| `KAFKA_BOOTSTRAP` | the Redpanda broker; empty keeps the witness on the log stream |
| `STELLAR_CALLS_SINK` | `stdout` writes call records to the log only |
| `CALLIOPE_NOTES_SCOPE`, `CALLIOPE_DOCUMENTS_SCOPE`, `CALLIOPE_COMMENTS_SCOPE`, `CALLIOPE_GOVERNANCE_SCOPE`, `CALLIOPE_ISSUES_SCOPE`, `CALLIOPE_THREADS_SCOPE` | tenant scope names in chaos |
| `CALLIOPE_CONVERGE_MODE` | converge-witness mode for the container write |

## Secrets

| Name | Path | Used for |
| :--- | :--- | :--- |
| `calliope-tag-seed` (key `AGLAIA_TAG_SEED`) | OpenBao `fleet/data/charon/AGLAIA_TAG_SEED`, via ExternalSecret | `tag_seed_read`. Optional: without it the verb answers `not_found` and tags show uncoloured. |
| `aether-db-server-ca` | cluster Secret, mounted at `/etc/stellar/aether-db-ca` | verifying the Postgres server |

## Health and observability

| Signal | Where |
| :--- | :--- |
| Liveness / readiness | exec probes fetching `http://127.0.0.1:8207/openapi.json` (200 expected) |
| Image healthcheck | `/live` on the REST door |
| Also served by the door | `/ready`, `/metrics` |
| Traces | OpenTelemetry, service name `calliope`, one span per request |
| Call log | `calliope._ops.calls` on Redpanda, or stdout |

## Operator CLIs

Run from a checkout that can reach the stores. The deployed image ships only the bundled server, so these cannot run inside it. Each supports `--probe` or `--dry-run` for a count-only pass; read the script header before using a flag you have not used.

| Script | Purpose |
| :--- | :--- |
| `mcp/backfill-notes.ts` | publishes every existing note to the consciousness bus. Idempotent. Needs `DATABASE_URL`, `CHAOS_URL`, `KAFKA_BOOTSTRAP`. |
| `mcp/backfill-index.ts` | pushes bodies to the similarity index (`CALLIOPE_INDEX_URL`) |
| `mcp/migrate*.ts` | the one-off carve and archive migrations, parity-gated, nonzero exit on mismatch |
| `scripts/census-doubled-slots.ts` | census of doubled slots |

## Failure modes

| Symptom | Cause | Action |
| :--- | :--- | :--- |
| Pod refuses to start, "port unset" | `STELLAR_REST_PLAINTEXT_PORT` missing | restore the env in the flux manifest |
| Start fails with `DATABASE_URL is required` | pg backend selected without a DSN | set `DATABASE_URL` |
| Readiness fails, DB TLS errors | the `aether-db-server-ca` mount or SVID auth broke | check the Secret and the spire CSI socket |
| Write verbs answer 401 or 403 | missing, expired (over 120 s) or replayed act assertion | re-issue the assertion through charon |
| Writes fail with a conflict | the container changed since the caller read it | re-read, then retry |
| `search` returns nothing | eros unreachable or the source is empty | check `CALLIOPE_EROS_URL` and eros health |
| Tags uncoloured | `calliope-tag-seed` Secret missing | check the ExternalSecret sync |
| Broker down | witness and consciousness publishing log once per beat | requests are not affected; restore Redpanda |
