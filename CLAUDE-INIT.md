Codebase orientation for AI sessions. Posture and governance live in
AGENTS.md (poured, gitignored; run `gavel` to regenerate, never hand-edit);
this file is the repo-specific map, read on demand.

## Overview

`calliope` is the **prose/body facet** of the Forge/Pantheon constellation. It
stores and serves node **bodies** (ordered prose blocks) behind a REST door,
and is the direct peer of `clotho`, the **work/graph** facet: clotho owns graph
structure (parent/dependsOn/status/...), Calliope owns every body (prose notes
and work-node plan prose) [Rob's decision, 2026-07-04, `docs/body-facet.md`].

It is a Go star (go-repo-template v0.42.2, variant `star`, `mcp: true`), ported
in place from TypeScript. Module `git.notusmi.com/rob/calliope`, `go 1.27.3`,
on `stellar-core-go` and `aiws-lib`. Any doc, memory or old commit describing
`apps/calliope`, bun, turbo or vitest describes the pre-port tree.

The Muse shed its UI on 2026-07-04 (spec `001-muse-sheds-ui`): the editor moved
to `@forge/aglaia`; this repo is verbs only.

**The model today (Git for Ideas, specs 039-047):** prose is content-addressed
blobs in Calliope's Postgres; the tree (containers, slots, positions) and its
history are facts in the `chaos` graph; one save is one graph transaction. The
older `sections`/`supersessions`/`comments_on` tables are dropped. The C2-C5
carves (`specs/002`-`005`) are history; `docs/body-facet.md` still holds the
ownership ruling.

## Module map

```
cmd/calliope/            the served binary: config.go (env), backend.go (pg|fixture),
                         door.go (mcpserve.Arm, REST door), actgate.go (act gate on
                         stellar-core-go caller), personal_history.go, main.go;
                         replay_test.go replays contract/tape against the Go fixture door;
                         openapi_compare_test.go holds the served document to openapi.json
cmd/calliope-sidecar/    desktop sidecar, thin main over internal/desktop
cmd/calliope-payload/    assembles the sidecar's Postgres + chaosstore payload
internal/verbs/          every verb, tool definitions, inputschema/, outputschema/ (embedded)
internal/chaosdial/      Dial; Live (mcpclient to chaos), Fixture (deterministic ids:
                         seq as 64-hex, txSeq); wire types, refusals, styx, notes scope,
                         author in context.Context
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
contract/tape/           the recorded wire contract (FORMAT.md, tape.schema.json)
openapi.json             the TypeScript build's document; stays the comparison baseline
deploy/ouranos/          provider contract (who may call which verb)
specs/                   spec-kit feature specs, historical
rules/sast/fleet-go.yml  opengrep ruleset (CI-emitted)
```

## Entry points

- **`cmd/calliope`** serves the REST door on `STELLAR_REST_PLAINTEXT_PORT`
  (8207 in the image); the only listener, no `/mcp`. `CALLIOPE_MCP_BACKEND=fixture`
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
(changelog, SAST ruleset, comment stripping): fetch and fast-forward before
the next push. A diff-coverage check fails changed lines no test executes.

go.mod and go.sum are hand-maintained: copy `go.sum` lines from siblings that
require the same versions (clio, gavel, eros); CI's module verification names
what is missing.

Real-engine tests sit behind the `engine` build tag; CI does not run them.
Postgres-backed behaviour is otherwise pinned by recording fakes.

## The tape is the contract

`contract/tape/*.json` was recorded on the TypeScript build's fixture backend.
Go replayers (`cmd/calliope`, `internal/desktop`) replay it: 72 fleet cases
(one recorded hand-back, `door/routing-refusals` step 16) and 8 sidecar cases.
Placeholders `<<instant>>`, `<<any>>`, `<<uuid>>`, `<<hex64>>`. Where a replay
fails, change the Go code to reproduce the recorded value, never the tape.
Refusal codes, statuses and `detail` strings are byte-identical to the
TypeScript build unless a commit body names the delta.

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
- **`openapi.json` is not regenerated.** The tape names it
  (`{"$file":"openapi.json"}`); the Go-served document is compared to it with
  an allow-list in `openapi_compare_test.go`.
- `AGENTS.md`/`CLAUDE.md` are poured and gitignored; a fresh clone lacks them.

## Related repos

- **`aglaia`**: received the editor UI; source of the block-op telemetry
  ingested by `writing_deltas_ingest`.
- **`clotho`**: the work/graph facet, Calliope's direct peer.
- **`chaos`**: the graph substrate; the tree and note graph are written there
  through `internal/chaosdial`. Its repo also supplies `cmd/chaos`, built into
  the sidecar payload as `chaosstore`.
- **`eros`**: the ranked search behind `search` and the consumer of the
  `consciousness` topic.
- **`grace`**: the Tauri desktop shell that spawns the sidecar.
- **`vault-mcp`**: the vault write-gate; its dissolve path calls `dissolve_note`.
- **`hades`**: the gateway fronting every star east-west (`hades.toml`
  `[stars]`, not in this repo).
