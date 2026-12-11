# Development

## Layout

A Go star from `go-repo-template` (variant `star`, `mcp: true`). `cmd/` holds the three entry points, `internal/` the packages ([Architecture](architecture.md)). Other top-level paths: `contract/tape/` (the recorded wire contract), `specs/` (spec-kit feature specs, historical), `rules/sast/` (the opengrep ruleset), `openapi.json`, `docs/`.

Read [`CLAUDE-INIT.md`](https://git.notusmi.com/rob/calliope/src/branch/main/CLAUDE-INIT.md) for the repo map sessions load.

## CI is the only build

No agent builds, tests or lints on a workstation: no `go build`, `go test`, `go vet`, `go run`, no linters. `gofmt` and `go doc` are allowed. Commit, push, then read the cluster's CI through the Hades gateway (`repo_ci_await`, `repo_ci_logs`).

The gate lane formats, vets, tests (`go test -race`) and scans (opengrep rules in `rules/sast`, vulnerability check); a diff-coverage check fails changed lines that no test executes. The build lane compiles `./cmd/calliope` and stages it at `release/` for the Dockerfile.

CI adds bot commits after a push (`style: gofmt`, the ruleset copies): fetch and rebase before pushing again.

For a safe local run of the server (by a human), `CALLIOPE_MCP_BACKEND=fixture STELLAR_REST_PLAINTEXT_PORT=8207 go run ./cmd/calliope` is in-memory.

There is no `mkdocs.yml`: CI derives the site configuration from the `docs/` tree, builds it strict and publishes it to Backstage on landing.

## Tests

Standard `testing`, table tests next to the code they pin. They use the fixture dial and fake pools; no live network or database. Tests that need the real bundled engine sit behind the `engine` build tag and CI does not run them.

The tape is the contract:

| Replayer | Door | Files |
| :--- | :--- | :--- |
| `cmd/calliope/replay_test.go` (`TestContractTape`) | rest, on the Go fixture backend | every file but `sidecar.json`; the steps the Go door answers differently are named, with reasons, in `unreproducible()` |
| `internal/desktop/tape_test.go` | sidecar | `sidecar.json` |

Each replayer pins its case count (`restCases`, `sidecarCases`). Every tape file is validated against `contract/tape/tape.schema.json`. Where a replay fails, the Go code changes to reproduce the recorded value, never the tape. `openapi.json` is the committed copy of the document the star serves; `TestOpenAPI` in `cmd/calliope/star_test.go` holds the two byte for byte.

## How a change lands

1. Work in a worktree on a branch named for the board item.
2. Commit with the changelog grammar (`feat:`, `fix:`, `docs:` and so on); the `changelog` skill picks the version bump.
3. Open the pull with `git_pr`. The door runs the gate lane, then lands the pull with a two-parent merge once CI is green. Squash merges are not allowed.
4. The build lane builds the image on the push to `main`; flux rolls it.

Governance and rules live in Calliope and foundry-stocks, not here.
