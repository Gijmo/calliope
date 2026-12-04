# calliope

The Notes & Prose Muse's wire: the service that stores and serves note and work-node bodies for the Forge fleet. Blobs live in Calliope's own Postgres, the tree and its history live in the `chaos` graph, and one save is one transaction. Written in Go.

Full documentation is the TechDocs site for this repo (source in [`docs/`](docs/index.md)):

- [Overview](docs/index.md), [Architecture](docs/architecture.md), [Operations](docs/operations.md), [Reference](docs/reference.md), [Development](docs/development.md)
- Agent orientation: [`CLAUDE-INIT.md`](CLAUDE-INIT.md)

## Layout

- `cmd/calliope`: the REST door the image runs
- `cmd/calliope-sidecar`: the desktop sidecar for Grace
- `cmd/calliope-payload`: assembles the sidecar's Postgres and chaosstore payload
- `internal/`: the packages; `contract/tape/`: the recorded wire contract

## Quickstart

CI is the only build: push a branch and read the gate. A human can run the fixture backend locally:

```sh
CALLIOPE_MCP_BACKEND=fixture STELLAR_REST_PLAINTEXT_PORT=8207 go run ./cmd/calliope
```

The server answers on `http://127.0.0.1:8207` (`/live`, `/openapi.json`, `/v1/...`).
