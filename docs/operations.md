# Operations

## Deploy path

The manifest is the HelmRelease `prime/calliope/helmrelease.yaml` in the `flux` repo; the StarChart chart renders the ServiceAccount, Deployment and Service from it. The `calliope-tag-seed` ExternalSecret is `prime/calliope-tag-seed.yaml`. The image pin is `images/calliope.yaml` in the `deploy/pins` repo, which Flux's image automation moves. The image is built by the door's lanes on the push to `main`; the Dockerfile only copies the prebuilt `release/calliope` binary onto the fleet Go base (distroless static). There is no deploy workflow in this repo.

The pod runs non-root (uid 65532), with a read-only root filesystem, all capabilities dropped, requests `10m` CPU and `152Mi`, limit `384Mi` memory.

## Configuration

The HelmRelease and the StarChart chart set what production needs; a variable neither sets uses its default.

| Variable | Meaning |
| :--- | :--- |
| `STELLAR_REST_PLAINTEXT_PORT` | the REST door port (`8207`); the process refuses to start without it |
| `DATABASE_URL` | the sovereign store DSN (without a password in svid mode) |
| `STELLAR_DB_AUTH` | `svid` presents the pod's SPIFFE SVID as the DB credential |
| `CALLIOPE_MCP_BACKEND` | `fixture` selects the in-memory backend; anything else is `pg` |
| `CALLIOPE_CHAOS_REST_URL` | the chaos REST endpoint |
| `CALLIOPE_THEMIS_REST_URL` | the themis REST endpoint for `admit` |
| `CALLIOPE_DIRECT_CAPTURE` | exactly `on` sends graph writes as one chaos `capture`; anything else uses themis `admit` |
| `CALLIOPE_EROS_URL` | the eros endpoint behind `search` |
| `CALLIOPE_ACT_TRUST_DOMAIN` | the SPIFFE trust domain a caller's identity must live in |
| `CALLIOPE_CONSCIOUSNESS_EMIT` | `0` turns note-event publishing off |
| `KAFKA_BOOTSTRAP` | the Redpanda broker for the consciousness and telemetry producers and the focus consumer |
| `CALLIOPE_NOTES_SCOPE`, `CALLIOPE_DOCUMENTS_SCOPE`, `CALLIOPE_COMMENTS_SCOPE`, `CALLIOPE_GOVERNANCE_SCOPE`, `CALLIOPE_ISSUES_SCOPE`, `CALLIOPE_THREADS_SCOPE` | tenant scope names in chaos |
| `CALLIOPE_CONVERGE_MODE` | converge-witness mode for the container write |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | where telemetry is exported |

## Secrets

| Name | Path | Used for |
| :--- | :--- | :--- |
| `calliope-tag-seed` (key `AGLAIA_TAG_SEED`) | OpenBao `fleet/data/charon/AGLAIA_TAG_SEED`, via ExternalSecret | `tag_seed_read`. Optional: without it the verb answers `not_found` and tags show uncoloured. |
| `aether-db-server-ca` | cluster Secret, mounted at `/etc/stellar/aether-db-ca` | verifying the Postgres server |

## Health and observability

| Signal | Where |
| :--- | :--- |
| Liveness / readiness | `httpGet` on `/live` and `/ready`, port `8207` |
| Also served by the door | `/metrics`, `/openapi.json` |
| Traces | OpenTelemetry, service name `calliope`, one span per request |
| Logs | JSON on stderr |

## Operator CLIs

The migration, backfill and cleanup CLIs are retired, and so is the one-off doubled-slot census. The blob census is the `blob_census` verb.

## The desktop sidecar

`cmd/calliope-sidecar` is the binary Grace's Tauri shell spawns (`calliope-sidecar` / `calliope-sidecar.exe`). Its name, argv (`--root`, `--port`, `--parent-guard`) and stdout handshake line `{"event":"listening","port":N}` are contract; `--parent-guard` exits when stdin closes. It serves `GET /health` and `POST /body`.

### Building the Windows sidecar

Run by Rob, never by an agent or CI:

```sh
GOOS=windows GOARCH=amd64 go build -o calliope-sidecar.exe ./cmd/calliope-sidecar
```

The Linux binary is the same command without `GOOS`/`GOARCH`. The sidecar does not link the Kafka client: the search types live in `internal/search`.

### The engine payload

The sidecar boots a bundled Postgres and a `chaosstore` binary from `babychaos/` beside the executable (or the directory in `CALLIOPE_BABYCHAOS_DIR`; `CALLIOPE_CHAOSSTORE_BIN` overrides the chaosstore path). `cmd/calliope-payload` assembles that directory:

```sh
go run ./cmd/calliope-payload --platform windows --out dist/babychaos-windows --chaos ../chaos
```

`--platform` is `linux` or `windows` (required); `--out` defaults to `dist/babychaos-<platform>`; `--chaos` defaults to `$CHAOS_REPO`, else `../chaos`. It downloads the zonky embedded-postgres 17.5.0 jar from Maven Central (User-Agent `forge-research/1.0 (https://git.notusmi.com/rob/stellar-core)`), unpacks `pg/` with `tar -xJf`, and builds `chaosstore` from the chaos repository's `./cmd/chaos` with `-mod=vendor` (cross-compiled for `windows`). The chaos checkout must have a vendor directory.

## Failure modes

| Symptom | Cause | Action |
| :--- | :--- | :--- |
| Pod refuses to start and the log names `STELLAR_REST_PLAINTEXT_PORT` | the port variable is missing | restore `port` in the flux HelmRelease |
| Start fails with `DATABASE_URL is required` | pg backend selected without a DSN | set `DATABASE_URL` |
| Readiness fails, DB TLS errors | the `aether-db-server-ca` mount or SVID auth broke | check the Secret and the spire CSI socket |
| Write verbs answer 401 or 403 | the act assertion is malformed, already used, or names another verb or other arguments | re-issue the assertion through charon |
| Writes fail with a conflict | the container changed since the caller read it | re-read, then retry |
| `search` returns nothing | eros unreachable or the source is empty | check `CALLIOPE_EROS_URL` and eros health |
| Tags uncoloured | `calliope-tag-seed` Secret missing | check the ExternalSecret sync |
| Broker down | consciousness publishing logs once per beat | requests are not affected; restore Redpanda |
