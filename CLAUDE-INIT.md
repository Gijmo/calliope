Codebase orientation for AI sessions. Posture and governance live in
AGENTS.md (laid by gavel, gitignored, never hand-edit);
this file is the repo-specific map, read on demand.

## Overview

`calliope` is the **prose/body facet** of the Forge/Pantheon constellation. It
stores and serves node **bodies** (ordered prose blocks) behind a REST door,
and is the direct peer of `athena`, the **work/graph** facet: athena owns graph
structure (parent/dependsOn/status/...), Calliope owns every body (prose notes
and work-node plan prose) [Rob's decision, 2026-07-04, `docs/body-facet.md`,
which calls the work facet by its old name, clotho].

It is a Go star (go-repo-template, variant `star`, `mcp: true`), ported
in place from TypeScript. Module `git.notusmi.com/rob/calliope`,
on `stellar-core-go` and `aiws-lib`. Any doc, memory or old commit describing
`apps/calliope`, bun, turbo or vitest describes the pre-port tree.

There is no UI here: the editor is the `@forge/aglaia` package in `rob/theia`
(`packages/aglaia`), which `rob/grace` also uses; this repo is verbs only.

**The model today (Git for Ideas, specs 039-047):** prose is content-addressed
blobs in Calliope's Postgres; the tree (containers, slots, positions) and its
history are facts in the `chaos` graph; one save is one graph transaction. The
older `sections`/`supersessions`/`comments_on` tables are dropped. The C2-C5
carves (`specs/002`-`005`) are history; `docs/body-facet.md` still holds the
ownership ruling.

## Module map

```
cmd/calliope/            the served binary on stellar-core-go star.Run: main.go (Spec, Boot,
                         the focus job), config.go (env), backend.go (pg|fixture),
                         door.go (the body check), actgate.go (act gate on
                         stellar-core-go caller), personal_history.go;
                         replay_test.go replays contract/tape against the fixture star;
                         star_test.go holds the served document to openapi.json
cmd/calliope-sidecar/    desktop sidecar, thin main over internal/desktop
cmd/calliope-payload/    assembles the sidecar's Postgres + chaosstore payload
internal/verbs/          every verb, tool definitions, inputschema/, outputschema/ (embedded)
internal/chaosdial/      Dial; Live (mcpclient to chaos), Fixture (deterministic ids:
                         seq as 64-hex, txSeq); wire types, refusals, styx, notes scope,
                         author in context.Context. In production writes are one chaos
                         `capture` (CALLIOPE_DIRECT_CAPTURE=on); otherwise themis `admit`
internal/tree/           tree vocabulary, WriteContainer / ReadContainer / MoveBlocks /
                         PatchContainer, slot facts, transclusion, placement policy
internal/blobs/          ProseStore (pg or fixture), Gc (two-round mark then reap), RunCensus
internal/notes/          tags, create/delete/suppress/restore, properties, notes sink,
                         revision store, act replay store (jti), converge witness
internal/bus/            consciousness publisher, focus consumer, aglaia ingest, Eros provider
internal/search/         search types and SearchProvider (leaf: the sidecar links no Kafka)
internal/desktop/        local store (tsvector), babychaos bring-up, sidecar HTTP surface
internal/pgdb/           pgx pool over dbauth (SVID)
internal/instant/, internal/ordkey/   timestamps; fractional order keys (native)
internal/asserts/        test helpers
contract/tape/           the recorded wire contract (FORMAT.md, tape.schema.json)
openapi.json             the committed copy of the served /openapi.json, held byte for byte
specs/                   spec-kit feature specs, historical
rules/sast/fleet-go.yml  opengrep ruleset (an inert copy CI writes, like .golangci.yml)
```

## Entry points

- **`cmd/calliope`** serves the REST door on `STELLAR_REST_PLAINTEXT_PORT`
  (8207 in production); the only listener, no `/mcp`. Hades turns each verb into
  an MCP tool named `calliope_<verb>`. `CALLIOPE_MCP_BACKEND=fixture`
  selects the in-memory backend; otherwise pg, which needs `DATABASE_URL`.
- **`cmd/calliope-sidecar`**: argv `--root DIR --port N --parent-guard`; stdout
  handshake `{"event":"listening","port":N}`; `GET /health`, `POST /body`.
  Grace's Tauri shell spawns `calliope-sidecar` / `calliope-sidecar.exe`; name,
  argv and handshake are contract. Windows build (run by Rob, not an agent):
  `GOOS=windows GOARCH=amd64 go build -o calliope-sidecar.exe ./cmd/calliope-sidecar`.
- **`cmd/calliope-payload`**: `--platform linux|windows [--out] [--chaos]`;
  see `docs/operations.md`.
- Not ported: the stdio MCP entry, the bun bundler, the Bun `--compile`
  sidecar build, one-off scripts (doubled-slot census), the `index.ts` barrel.

## Build / test: CI is the only compiler

No local build, test, lint or type-check on this host: no `go build/test/vet/run`,
no gopls, staticcheck or golangci-lint, no cargo, no bun/npm/node. `gofmt` and
`go doc` are fine. Commit, push, then `repo_ci_await` (`early_red: true`) and
`repo_ci_logs` (depth 3, then 5 with `atom=`). CI adds bot commits after a push
(`style: gofmt`, `chore(rulesets): ...`): fetch and rebase before the next push.
A diff-coverage check fails changed lines no test executes, and
`fleet:no-narrative-comments` rejects comments that explain. `CHANGELOG.md` and
`docs/reference/` are rendered after landing by the `docs:follow` bot; do not
hand-edit them.

The suite is `go test -race ./...` (atom `go:test-race`). One test:
`go test -race -run '^TestContractTape$' ./cmd/calliope`. Both run in CI only.

`go mod tidy` and module downloads are refused here too. For a new dependency,
edit go.mod and go.sum by hand (Renovate does the routine bumps): copy `go.sum` lines from siblings that
require the same versions (clio, gavel, eros); CI's module verification names
what is missing.

Real-engine tests sit behind the `engine` build tag; CI does not run them.
Postgres-backed behaviour is otherwise pinned by recording fakes, so no gate
runs your SQL or DDL against a real Postgres.

## Production

Land with `git_pr` action=open. The gate compiles the release, the build lane
copies it into the image (`Dockerfile` has no build stage), and Flux rolls the
pod. Env and resources are in the `flux` repo at
`prime/calliope/helmrelease.yaml`; the image pin is in the `pins` repo at
`images/calliope.yaml`. `docs/operations.md` lists the environment variables.

Schemas have no migration files: `internal/blobs`, the revision store and the tag
store each run idempotent DDL at boot, and any failure ends the process. A DDL
mistake passes the gate and then crash-loops the new pod while the old one keeps
serving, so confirm the rollout after landing one. Editing a column inside
`CREATE TABLE IF NOT EXISTS` does not change the live table.

## The tape is the contract

`contract/tape/*.json` was recorded on the TypeScript build's fixture backend.
Go replayers (`cmd/calliope/replay_test.go`, `internal/desktop/tape_test.go`)
replay it; `contract/tape/FORMAT.md` has the rules and placeholders. Where a
replay fails, change the Go code to reproduce the recorded value, not the tape.
Edit the tape only for a wire change that is itself the point of the commit, and
update the case count the replayer pins (`restCases`, `sidecarCases`) when you
add a case. The few steps the Go door answers differently are named, with
reasons, in `unreproducible()` in `replay_test.go`.

## Conventions and gotchas

- **`order_key` compares as raw bytes, `COLLATE "C"`.** `internal/ordkey` is the
  one place; aiws-lib `id/fracindex` refuses calliope's stored keys.
- **A block's id is its slot, not a content hash.** Identical prose in two slots
  is two slots; blobs are deduplicated, the tree names them.
- **Blob first, one admit.** A failed admit leaves only unreferenced blobs; the
  census reaps them, and only on a complete tenant roster.
- **The note verbs take a body surface (`tree.NoteBodies`),** not a body client.
- **Athena's `hasBody` literal is not a Calliope body** (`docs/body-facet.md`).
- **The author rides `context.Context`** (`chaosdial.WithAuthor`,
  `WithCallerSubject`, `OnBehalfOf`); there is no ambient request state.
- **Search types are in `internal/search`,** not `internal/bus`.
- **No `//nolint`, no narrative comments;** a hand-rolled class where an
  aiws-lib package exists needs a stated reason.
- **`openapi.json` is edited by hand.** `TestOpenAPI` fails on any byte that
  differs from the served document, and any verb name, description, schema or
  class changes it. Its log lists the differing fields; it does not carry the
  file, so `just openapi-unarmor` has nothing to read, and `just openapi` runs
  Go, which is refused here.
- **A new verb** needs its definition in `internal/verbs/tooldefs.go` (which also
  sets its class), `inputschema/<verb>.schema.json` and
  `outputschema/<verb>.schema.json`, a registration under the facets it reads in
  `verbs.go`, the verb count in `TestTheSurfaceIsTheBootedSurface`, and
  `openapi.json`. A missing definition or schema panics at boot. A verb whose
  facet is not wired is absent, not refused.
- **Two gates run before a verb.** The door refuses every human who is not Rob,
  on every verb and `/openapi.json` (`personal_history.go`). `actgate.go` then names the author of a
  write from a verified act assertion or the waypoint's caller. A new write verb
  that should carry Rob's authorship must be added to `notes.WriteVerbPaths` and
  to the rob-tier table in `personal_history.go`.
- **Retract a tree fact in the graph that holds it,** not in the caller's scope:
  a note's block is born in `notes` and may be rewritten by another tenant. Use
  `tree.HeldGraphs` / `ContentHeldGraphs`; a retraction in the wrong graph
  removes nothing and leaves two live contents on one slot.
- **`just admin` cannot work here:** it runs `calliope admin`, a word this binary
  does not define.
- `AGENTS.md`/`CLAUDE.md` are laid by gavel and gitignored; a fresh clone lacks
  them.

## Related repos

- **`theia`** (`apps/aglaia`): the writing UI, through charon; source of the
  block-op telemetry ingested by `writing_deltas_ingest`.
- **`athena`**: the work/graph facet, Calliope's direct peer.
- **`glaucus`**: keeps each thread's prose as blocks in a Calliope container.
- **`chaos`**: the graph substrate; the tree and note graph are written there
  through `internal/chaosdial`. Its repo also supplies `cmd/chaos`, built into
  the sidecar payload as `chaosstore`.
- **`eros`**: the ranked search behind `search` and the consumer of the
  `consciousness` topic.
- **`grace`**: the Tauri desktop shell that spawns the sidecar.
- **`vault-mcp`**: the vault write-gate; its dissolve path calls `dissolve_note`.
- **`hades`**: the gateway fronting the stars for sessions; it reads this star's
  verbs from `/openapi.json`, so a new verb needs no change there.
