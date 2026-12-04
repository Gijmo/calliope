Codebase orientation for AI sessions. Posture and governance live in
AGENTS.md (furnace-compiled); this file is the repo-specific map, read on
demand.

Note: `AGENTS.md` and `CLAUDE.md` now exist in this worktree — both are
furnace-provisioned (`furnace pour`) and gitignored (`.gitignore`'s
"furnace-provisioned" block), so they won't show up in a bare `git status`
or a fresh clone until poured. Don't hand-edit them; run `furnace stoke` to
regenerate. Fleet role below still leans on source + package.json where the
governance doc doesn't cover repo-specific structure.

## Overview

`@forge/calliope` is the **prose/body facet** of the Forge/Pantheon
constellation. It stores and serves node **bodies** (ordered prose sections)
behind an MCP server, and is the direct peer of `clotho`, the **work/graph**
facet — clotho owns graph structure (parent/dependsOn/status/…), Calliope
owns every body (prose notes AND work-node plan prose) [Rob's decision,
2026-07-04, recorded in `docs/body-facet.md`].

**Critical context: the Muse shed its UI on 2026-07-04** (spec
`001-muse-sheds-ui`). Before that date this repo ALSO shipped the ProseMirror
editor component (`NodeBodyEditor`). That UI moved to `@forge/aglaia`; this
repo kept only the verbs. Any doc, memory, or old commit describing Calliope
as "the editor" is describing the pre-split state — treat as historical, not
current. Current identity: service-only, `apps/calliope/src/mcp/` is the
whole product surface.

**Critical context: the repo became a turbo monorepo on 2026-07-10**
(`chore/adopt-frontend-template`, flat → monorepo). Any doc, memory, or old
commit referencing bare `src/...` paths at the repo root is describing the
pre-adoption layout — the package now lives at `apps/calliope/`; root
`package.json` only has `turbo run <task>` delegating scripts. Workspaces are
`apps/*` (just `calliope` today) and `packages/*` (reserved by the template,
unused).

Since the Muse-sheds-UI split the repo has taken on several more cuts, each
carving something out of the legacy monolith (`phdb`) onto this star, plus a
few smaller additions that never got their own spec-kit dir:

- **C2** (`specs/002-facet-carve-sovereign-store`) — bodies move off the
  shared graph substrate (`chaos`/`urania`) into Calliope's own Postgres
  (`calliope-db`). This is the current default storage.
- **C3** (`specs/003-prose-strangle-move`) — the dissolved-vault-note archive
  (`phdb history.documents`) moves here as the **document store**.
- **C4** (`specs/004-notes-and-revision`) — the frozen git-for-ideas archive
  (`phdb history.file_revisions` / `history.revision_triple_deltas`) moves
  here as the **revision store**. Capture stopped 2026-05-27; this is
  read-only history now (go-forward instrumentation is Aglaia's block-op
  stream).
- **C5** (`specs/005-dissolution-residuals.md`) — archives the now-retired
  dissolution-bridge's bookkeeping tables as frozen historical record.
- **A11** (no spec dir) — `apply_section_ops`: the block-grain transactional
  write (add/update/delete/reorder in one all-or-nothing batch); served by the
  desktop sidecar only.
- **A8** (no spec dir) — `read_body_revisions` / `read_body_at`: the
  history reads; served by the desktop sidecar only.
This star also publishes an op-contract heartbeat to Redpanda (no C-number).
It was `mcp/heartbeat.ts` until 2026-09-17; the publisher is the core's now
(`startHeartbeat`, `@forge/stellar-core-ts` 0.12.0) and `mcp/http.ts` is the
one call site — it supplies the star name and the per-beat standing, and
nothing else.

- **039–047 — GIT FOR IDEAS (2026-08-16, the current model).** The whole
  storage story above is superseded: blobs (039) + the tree in chaos
  (040) + container write/read/history (041/042) + the full production
  migration with archived parity report (043) + blob GC (044) + the
  desktop engine (045, baby chaos) + the fs-backend deletion (046) + the
  cut (047 — the old verb families retired, `sections`/`supersessions`/
  `comments_on` DROPPED from production). Read the README's "Body model"
  and "MCP tools" sections first; the C2–C7 material above is history.

## Architecture / module map

Repo root is a turbo monorepo; everything below is under `apps/calliope/`
unless marked otherwise.

```
apps/calliope/
  src/
    types.ts            Section, SectionInput, BodyClient (what the desktop engine
                         store implements), NoteBodies (readBody/saveBody — what
                         the note verbs take; `container-body.ts` implements it
                         over the container tree), BodyPointer
    index.ts            package's public export surface (@forge/calliope)
    order-key.ts        fractional order-key scheme: between(a,b), sequence(n),
                         compareKeys() — byte-wise COLLATE "C" semantics
    local-store.ts      LocalEngineStore: the desktop's BodyClient over the baby-chaos
                         engine (node id = root-relative markdown path), plus the
                         tsvector search index (`local_search`).
    document-store.ts   DocumentStore (C3): PgDocumentStore + FixtureDocumentStore.
                         Dedup key (source_path, raw_hash); mirrors the phdb HTTP
                         /write/document wire contract verbatim so vault-mcp's
                         dissolve payloads pass through unchanged.
    revision-store.ts   RevisionStore (C4): PgRevisionStore + FixtureRevisionStore.
                         file_revisions + revision_triple_deltas, ids preserved
                         verbatim from phdb. Blob shas are POINTERS ONLY — blob
                         content lives in the vault's own git repo, never here.
    mcp/
      backend.ts         env -> BackendKind ("pg"|"fixture") -> Backend (the
                          revisions / chaos / containers / tags facets).
                          backendKind() and makeBackend()/prepareBackend() are the
                          seam every entrypoint calls through. initBackend()
                          bootstraps the pg schemas (blobs via
                          BlobStore.ensureSchema) async, before serving.
      server.ts          createServer(options) -> McpServer. The fleet surface is
                          the container surface (write_container/move_blocks/
                          read_container/container_history, iff containers facet;
                          blob_census iff its gc) + the _note four (iff chaos and
                          containers facets) + tags (iff tags) + search/unpin/
                          copy_reference + look (iff focus and containers) +
                          file_revisions/revision_deltas (iff revisions).
      tools.ts           Pure handler functions (readBody/writeBody/
                          applySectionOps/readBodyRevisions/readBodyAt — the
                          desktop sidecar's dialect — plus copyReference/look/
                          unpin/createNote/tags).
      main.ts            calliope-mcp bin: stdio transport.
      http.ts             calliope-mcp-http bin: StreamableHTTPServerTransport,
                          stateless (sessionIdGenerator: undefined), POST /mcp
                          only (GET/DELETE not offered — no SSE, no sessions).
                          resolvePort(): PORT || CALLIOPE_MCP_PORT || 8204.
      consciousness-emit.ts the consciousness producer (pass 4): one ConsciousnessEvent
                          per note write on the fleet bus, keyed by eros's record id;
                          the retired calliope-notes stream's successor
      note-projection.ts  the note as the index sees it: blocks + hasTag edges +
                          provenance attributes + tree history, assembled at publish
      (heartbeat.ts is gone — deleted; the beat is `startHeartbeat` from
                          @forge/stellar-core-ts, called from mcp/http.ts: it
                          publishes to calliope._ops.heartbeat on Redpanda,
                          KAFKA_BOOTSTRAP, default redpanda:29092, every 30s.
                          Degrades gracefully — a broker that never connects logs
                          once per beat; never throws into the request path.)
      sidecar.ts          the desktop's loopback REST surface over LocalEngineStore:
                          the path-addressed verbs (read_body/write_body/
                          apply_section_ops/read_body_revisions/read_body_at),
                          tags, search, mentions.
  __tests__/            vitest, one spec file per src module; verbs are driven
                        against the fixture backend (FixtureChaosDial,
                        FixtureBlobStore, FixtureTagStore, FixtureRevisionStore)
                        and `helpers/memory-bodies.ts` where only a body surface
                        is needed — no live network or DB.
docs/body-facet.md    C2 ownership/definition record — read this before
                       touching anything about what a "body" is or who owns it.
specs/                 spec-kit feature specs, one dir per cut (only the earliest
                       five cuts got a spec-kit dir; A8/A11 shipped
                       docstring-only):
  001-muse-sheds-ui/            the editor-UI split (mirrors aglaia's 001-the-split)
  002-facet-carve-sovereign-store/   the pg carve (C2)
  003-prose-strangle-move/      the document strangle (C3)
  004-notes-and-revision/       the revision re-home (C4)
  005-dissolution-residuals.md  the dissolution-bridge archive (C5, spec-lite)
rules/sast/dataflow.yml   opengrep vendored taint ruleset — the CI SAST gate
turbo.json              root task graph: lint/typecheck/test depend on ^build;
                       build outputs .next/**, dist/**
star.toml                DERIVED by the Hephaestus foundry — do not hand-edit.
                       Conformance target for the shared admission gate: image
                       ref, entrypoint (apps/calliope/src/mcp/http.ts), policy bundle.
Dockerfile             multi-stage bun build on stellar_core:bun-mcp (digest-pinned);
                       manifests copied + `bun install --frozen-lockfile` BEFORE
                       source (cache-layer ordering, see the file's own comment);
                       bundles apps/calliope/src/mcp/http.ts --target=bun into
                       ONE server.js — the runtime stage ships no node_modules AND
                       no source tree; HEALTHCHECK via bun fetch against /mcp
                       (expects 405, proving the server answers).
```

**Retired, do not look for:** `compose.yaml` and the per-repo deploy workflow
— both dropped when deploy moved to the shared services lane (2026-07,
"services lane owns deploy now"). There is no local `infra/` either.

## Entry points

- **`calliope-mcp`** bin -> `apps/calliope/src/mcp/main.ts` -> stdio MCP
  server. Run locally (from `apps/calliope/`): `bun run start` (equivalently
  `bun run src/mcp/main.ts`).
- **`calliope-mcp-http`** bin -> `apps/calliope/src/mcp/http.ts` ->
  streamable-HTTP MCP server on `POST /mcp`, port `8204` default. Run
  locally: `bun run start:http`. This is what the deployed image's bundled
  `server.js` runs (`Dockerfile` CMD) — the image does NOT run this file
  directly; it runs the `bun build --target=bun` output.
- **Library** — `apps/calliope/src/index.ts`, consumed as `@forge/calliope`
  (a source import via `file:../calliope`, no build step in dev). Exports
  the `Section`/`BodyClient` types, `order-key` helpers, and the C3/C4 store
  classes.
- **Operator CLIs are retired.** The migration, backfill and cleanup scripts
  (`mcp/migrate*.ts`, `mcp/backfill-*.ts`, `mcp/drop-*.ts`,
  `mcp/cleanup-tags.ts`, `mcp/retype-memory-bodies.ts`) are deleted; the 043
  parity report stays archived under `specs/043-migrate-tree/`.

## Build / Test / Run

From the repo root, `package.json` scripts delegate to `turbo run <task>`,
which fans out to the one workspace (`apps/calliope`); bun runs TypeScript
directly in dev/test, no build step, no `dist/` until `bun run build`:

```sh
bun install                # deps (packageManager: bun@1.3.14, engines.node >=22.13)
bun run lint                # turbo run lint -> eslint . (strictTypeChecked + stylisticTypeChecked)
bun run typecheck           # turbo run typecheck -> tsc --noEmit
bun run test                # turbo run test -> vitest run
bun run format              # prettier --write "**/*.{ts,tsx,json,css}" — .md excluded (see prettierignore/CI note below)
bun run format:check
bun run gate                # format:check && turbo run lint typecheck test build
```

From `apps/calliope/` directly: `bun run test:watch` (vitest), `bun run
start` (calliope-mcp, stdio), `bun run start:http` (calliope-mcp-http,
:8204), `bun run dev` (`--watch` http.ts), `bun run build` (bundles
http.ts to `dist/server.js`).

Local dev backend defaults to `pg` (needs `DATABASE_URL` and a reachable
`calliope-db`); set `CALLIOPE_MCP_BACKEND=fixture` for the safe in-memory one.
Tests drive `FixtureChaosDial`/`FixtureBlobStore`/`FixtureDocumentStore`/
`FixtureRevisionStore` — no live network or DB needed to run `bun run test`.

CI is the door's lanes, NOT a local `deploy.yml` (retired — deploy now lives
in the shared services lane, out of this repo): the gate lane on
`pull_request` (bun install + `bun run gate` + audit + opengrep) and the build
lane on push to `main` (`docker build .`). Publish/sign/scan/deploy mechanics
live in the lanes, not here.

## Conventions and gotchas

- **Bun, not Node, at runtime.** The Dockerfile builds with `oven/bun` and
  ships a single bundled `server.js` via `bun build --target=bun`; there is
  no `node_modules` in the image. Locally, `bun run <script>` is the only
  supported invocation — don't reach for `npm`/`node` directly.
- **`order_key` compares as raw bytes, `COLLATE "C"`, never numerically.**
  `src/order-key.ts`'s `compareKeys`/`sequence`/`between` are the single
  source of that semantics — don't reimplement key comparison ad hoc.
- **A block's id is its slot, not a content hash.** Two blocks with identical
  prose are two distinct slots; prose is content-addressed in the `blobs`
  table (`blob-store.ts`), and the tree in chaos names the blobs.
- **The note verbs take `NoteBodies`, not a body client.** `containerBodies`
  (`container-body.ts`) reads and writes through the tree; the `sections`
  table is dropped in production.
- **Athena's `hasBody` literal is NOT a Calliope body.** `docs/body-facet.md`
  flags this explicitly: `revise_section_node` can write a `hasBody` literal
  on planning-graph section-nodes — a different mechanism, different grain,
  no section tree. Don't conflate the two when reasoning about "who owns
  this prose."
- **The old `compose.yaml`-based deploy is retired** (see the Deploy note at
  the end of the module map) — deploy secrets/interpolation guards for
  `calliope-db`'s password now live in the shared services-lane pipeline,
  not in this repo. Don't go looking for a local `docker compose up` guard;
  it isn't here anymore.
- **`eslint.config.mjs` ignores `**/*.config.*`** including itself and
  `vitest.config.ts` — don't expect lint to catch issues in those files.
- **vitest `^5` is a FLOOR that local mutation testing depends on; do not
  lower it.** `@stryker-mutator/vitest-runner@10` filters each mutant run
  with a `testNamePattern` it builds by joining suite and test names with
  `" > "`. vitest `<=3`'s own matcher (`getTaskFullName`) joins them with a
  single space, so under vitest 3 every test nested in a `describe()` failed
  the pattern and was SKIPPED: the runner executed zero tests per mutant,
  every mutant "survived", and Stryker printed a score anyway. Measured on
  the same tree: `bunx stryker run` went from 0 killed / `Ran 0.00 tests per
  mutant` on vitest 3.2.7 to 1,526 killed / 766 survived / 0 errors on
  vitest 5.0.1. The runner's peer range is `vitest >= 2.0.0`, so an install
  on the broken combination warns about nothing — the manifest floor is the
  only thing standing between you and a fictional score. CI was never
  affected (the `ts:mutation` atom scopes the diff itself and ignores
  `stryker.config.json`), which is why this survived unnoticed; see
  calliope#9782.
- **`stryker.config.json` sets `thresholds.break: 10` on purpose.** A local
  run that measures nothing scores 0.00 and now EXITS NONZERO instead of
  printing a plausible number. A silent zero is indistinguishable from a
  real verdict, which is the failure above; the floor is far below the
  41.18% the config's own `mutate` scope actually measures, so it fires on
  breakage rather than on a bad day.
- `AGENTS.md`/`CLAUDE.md` DO exist in this worktree (furnace-poured,
  gitignored) — see the top-of-file note. A fresh clone won't have them
  until `furnace pour` runs.

## Related repos

- **`aglaia`** — received the editor UI in the 2026-07-04 split
  (`@forge/aglaia`); its `specs/001-the-split` mirrors this repo's
  `001-muse-sheds-ui`. Also the source of the go-forward block-op
  self-instrumentation stream that supersedes the retired writing-delta
  analytics.
- **`clotho`** — the work/graph facet (board CRUD on nodes), a Python stack,
  Calliope's direct peer. Tool shapes here (read/write/append/edit) mirror
  clotho's conceptually, not its implementation.
- **`tantalus`** — the render surface for clotho's graph; imports the
  (now-Aglaia) editor for body text and/or calls Calliope's MCP tools.
- **`urania`/`chaos`** — the shared graph-substrate engine service. Pre-C2,
  the only home for bodies; now the tree and note graph are written to chaos
  through `chaos-client.ts`.
- **`athena`** — the planning-graph facet; a consumer of Calliope's body
  verbs (`revise_section_node`), the owner of the unrelated `hasBody`
  literal (see gotchas).
- **`vault-mcp`** — the vault write-gate; its dissolve path is the one live
  caller of `write_document` (step 2, `/dissolution/declare`, C5).
- **`phdb`** — the legacy monolith being strangled. `history.documents`
  (C3), `history.file_revisions`/`history.revision_triple_deltas` (C4), and
  the dissolution-bridge tables (C5) all migrate FROM phdb INTO Calliope;
  each migration's corresponding phdb CLI/MCP surface is deregistered after
  parity is confirmed.
- **Hades** — the MCP gateway that fronts every constellation star
  east-west, including `calliope-mcp` at `http://calliope-mcp:8204/mcp`
  (config: the gateway's own `hades.toml` `[stars]` table, not in this repo).
