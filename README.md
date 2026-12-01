# calliope

The Notes & Prose Muse's wire: the service that stores and serves note and work-node bodies for the Forge fleet. Blobs live in Calliope's own Postgres, the tree and its history live in the `chaos` graph, and one save is one transaction.

Full documentation is the TechDocs site for this repo (source in [`docs/`](docs/index.md)):

- [Overview](docs/index.md), [Architecture](docs/architecture.md), [Operations](docs/operations.md), [Reference](docs/reference.md), [Development](docs/development.md)
- Agent orientation: [`CLAUDE-INIT.md`](CLAUDE-INIT.md)

## Quickstart

```sh
bun install --frozen-lockfile
bun run gate                      # format, lint, typecheck, test, build

cd apps/calliope
CALLIOPE_MCP_BACKEND=fixture STELLAR_REST_PLAINTEXT_PORT=8207 bun run start:http
```

The server answers on `http://127.0.0.1:8207` (`/live`, `/openapi.json`, `/v1/...`).
