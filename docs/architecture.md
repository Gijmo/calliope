# Architecture

## Components

The module is `git.notusmi.com/rob/calliope`. Entry points are under `cmd/`, behaviour under `internal/`.

| Path | Role |
| :--- | :--- |
| `cmd/calliope` | the served entry point on stellar-core-go `star.Run`: Boot builds the backend and the consciousness publisher, the REST door serves the verbs behind the act gate, and the focus consumer runs as a job |
| `cmd/calliope-sidecar` | the desktop sidecar Grace's Tauri shell spawns; a thin main over `internal/desktop` |
| `cmd/calliope-payload` | assembles the Postgres and `chaosstore` payload the sidecar boots beside its executable |
| `internal/verbs` | every verb: the registry, tool definitions, input and output schemas (`outputschema/` is embedded verbatim), the REST wiring |
| `internal/chaosdial` | the `Dial` to chaos and themis: `Live` over the REST door, `Fixture` (the deterministic in-memory backend), wire types, refusals, styx addresses, the author carried in `context.Context` |
| `internal/tree` | the tree vocabulary and the write, read, move and patch paths; slot facts; transclusion; placement policy |
| `internal/blobs` | immutable deduplicated prose blobs (Postgres or fixture), the mark-and-sweep GC, `RunCensus` |
| `internal/notes` | tags, frontmatter as graph edges, hide and purge, the notes sink, revisions, the act gate's replay store, the converge witness |
| `internal/bus` | one event per note write on the fleet bus, the focus consumer, aglaia ingest, the Eros search provider |
| `internal/search` | the search types and the `SearchProvider` seam; a leaf package so the sidecar does not link Kafka |
| `internal/desktop` | the desktop engine: local store (Postgres `tsvector`), bundled Postgres and chaosstore bring-up, the sidecar HTTP surface |
| `internal/pgdb`, `internal/instant`, `internal/ordkey` | the pgx pool, timestamp formatting, fractional order keys |

Dependencies come from `stellar-core-go` (`star`, `mcpserve`, `mcpclient`, `caller`, `dbauth`, `admitcapture`, `timefmt` and others) and `aiws-lib` (`resilience/retry`, `resilience/debounce`, `container/expiring`). `internal/ordkey` is native because `aiws-lib` `id/fracindex` refuses calliope's stored keys.

## The save path

```mermaid
sequenceDiagram
    participant C as Caller
    participant D as REST door
    participant G as Act gate
    participant W as tree.WriteContainer
    participant B as calliope-db (blobs)
    participant X as chaos
    C->>D: POST /v1/write_container
    D->>G: read the act assertion or the caller's identity
    G->>W: ops or replacements
    W->>B: mint blobs first (content-deduped)
    W->>X: ONE capture with the surviving tree facts
    X-->>W: transaction id
    W-->>C: result
```

With `CALLIOPE_DIRECT_CAPTURE` not `on`, the graph write is one themis `admit` instead of a chaos `capture`.

A container node holds `tree_member` edges to block slot nodes. Each slot has a fractional `tree_position` literal and a `tree_content` edge to a blob. A save computes the changed slots, mints blobs first, then writes all tree facts in one graph transaction. A save whose ops net to nothing writes nothing. History is the graph's own transaction log: any past state is the same tree read `as_of_tx`.

## Stores

| Store | Holds |
| :--- | :--- |
| `calliope-db` on `aether` (Postgres) | the `blobs` table, tag mirror rows, the frozen revision archive, act-assertion replay ids |
| `chaos` graph (per-tenant scope) | containers, slots, positions, facts, the transaction history |

Tenant scopes are `notes`, `documents`, `comments`, `governance`, `issues` and `threads`; each is its own scope name unless `CALLIOPE_*_SCOPE` overrides it. There is no Redis or SeaweedFS use. Kafka topics written: `consciousness` (note writes) and `aglaia.writing.deltas.v1` (`writing_deltas_ingest`).

## Identity and access

- ServiceAccount `calliope-sa`; the pod gets its SPIFFE identity from the CSI socket at `/run/spire/agent/public`, and `STELLAR_DB_AUTH=svid` makes each Postgres connection present the current SVID (`internal/pgdb`).
- Write verbs (`create_note`, `delete_note`, `move_blocks`, `restore_note`, `set_properties`, `write_container`) are declared rob-tier `attributed` in `cmd/calliope/personal_history.go`.
- The act gate (`cmd/calliope/actgate.go`, on stellar-core-go `caller`) decides authorship, not admission. An act assertion must name the verb it rides (`calliope_<verb>`), match the arguments digest and carry an unspent `jti`, or the call is refused; its human is the author. Without an assertion, a verified human relayed by a service is the author, any other verified subject is recorded as the caller, and a write that names neither still runs.
- calliope is a personal-history star: the door refuses every human who is not Rob before any route runs (`STELLAR_PERSONAL_HISTORY_GUARD=off` is the rollback).

## Design decisions visible in the code

- **Blob first, one graph write.** Blobs are mint-or-return, so a failed graph write leaves only unreferenced blobs, which the census reaps. The graph is never partially written.
- **Position keys compare as raw bytes** (`COLLATE "C"`). `internal/ordkey` is the only place that comparison lives.
- **Delete hides by default.** `delete_note` asserts `suppressed = "true"`; only `purge=true` retracts facts, and the log is never erased.
- **GC needs a complete roster.** `blob_census` reaps only when every tenant graph has reported its held blob ids, across two complete censuses.
- **Capability-gated verbs.** A verb is registered only when its facet exists; a missing facet means the verb is absent, not a silent fallback.
- **The tape is the contract.** `contract/tape/*.json` records the wire behaviour of the original TypeScript build on its fixture backend; Go replayers hold the Go door to it case by case.
- **Body-model prose is history.** The older `sections` table, `supersessions` and `comments_on` were migrated and dropped; see [Body facet](body-facet.md).
