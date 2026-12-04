# Development

## Layout

A Go star from `go-repo-template` (variant `star`, `mcp: true`). `cmd/` holds the three entry points, `internal/` the packages ([Architecture](architecture.md)). Other top-level paths: `contract/tape/` (the recorded wire contract), `deploy/ouranos/` (the provider contract), `specs/` (spec-kit feature specs, historical), `rules/sast/` (the opengrep ruleset), `openapi.json`, `docs/`.

Read [`CLAUDE-INIT.md`](https://git.notusmi.com/rob/calliope/src/branch/main/CLAUDE-INIT.md) for the repo map sessions load.

## CI is the only build

No agent builds, tests or lints on a workstation: no `go build`, `go test`, `go vet`, `go run`, no linters. `gofmt` and `go doc` are allowed. Commit, push, then read the cluster's CI through the Hades gateway (`repo_ci_await`, `repo_ci_logs`).

The gate lane formats, vets, tests (`go test -race`) and scans (opengrep rules in `rules/sast`, vulnerability check); a diff-coverage check fails changed lines that no test executes. The build lane compiles `./cmd/calliope` and stages it at `release/` for the Dockerfile.

CI adds bot commits after a push (the rendered changelog, the SAST ruleset copy): fetch and fast-forward before pushing again.

For a safe local run of the server (by a human), `CALLIOPE_MCP_BACKEND=fixture STELLAR_REST_PLAINTEXT_PORT=8207 go run ./cmd/calliope` is in-memory.

Docs: `uvx --with mkdocs-techdocs-core mkdocs build --strict`.

## Tests

Standard `testing`, table tests next to the code they pin. They use the fixture dial and fake pools; no live network or database. Tests that need the real bundled engine sit behind the `engine` build tag and CI does not run them.

The tape is the contract:

| Replayer | Door | Cases |
| :--- | :--- | :--- |
| `cmd/calliope/replay_test.go` (`TestContractTape`) | rest, on the Go fixture backend | the fleet files (72 cases; one recorded hand-back, `door/routing-refusals` step 16) |
| `internal/desktop/tape_test.go` | sidecar | `sidecar.json` (8 cases) |

Every tape file is validated against `contract/tape/tape.schema.json`. Where a replay fails, the Go code changes to reproduce the recorded value, never the tape. `openapi.json` is the TypeScript build's document; `cmd/calliope/openapi_compare_test.go` holds the served document to it with a named allow-list.

## How a change lands

1. Work in a worktree on a branch named for the board item.
2. Commit with the changelog grammar (`feat:`, `fix:`, `docs:` and so on); the `changelog` skill picks the version bump.
3. Open the pull with `git_pr`. The door runs the gate lane, then lands the pull with a two-parent merge once CI is green. Squash merges are not allowed.
4. The build lane builds the image on the push to `main`; flux rolls it.

Governance and rules live in Calliope and foundry-stocks, not here.
