# Architecture

## Components

The module is `git.notusmi.com/rob/calliope`. Entry points are under `cmd/`, behaviour under `internal/`.

| Path | Role |
| :--- | :--- |
| `cmd/calliope` | the served entry point: builds the backend, mounts the REST door (`mcpserve`), the act gate, the witness, the consciousness publisher and the focus consumer |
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

Dependencies come from `stellar-core-go` (`mcpserve`, `mcpclient`, `caller`, `producer`, `admitcapture`, `timefmt`) and `aiws-lib` (`resilience/retry`, `resilience/debounce`). `internal/ordkey` is native because `aiws-lib` `id/fracindex` refuses calliope's stored keys.

## The save path

```mermaid
sequenceDiagram
    participant C as Caller
    participant D as REST door
    participant G as Act gate
    participant W as tree.WriteContainer
    participant B as calliope-db (blobs)
    participant X as chaos / themis
    C->>D: POST /v1/write_container
    D->>G: verify act assertion or waypoint caller
    G->>W: ops or replacements
    W->>B: mint blobs first (content-deduped)
    W->>X: ONE admit with the surviving tree facts
    X-->>W: transaction id
    W-->>C: result
```

A container node holds `tree_member` edges to block slot nodes. Each slot has a fractional `tree_position` literal and a `tree_content` edge to a blob. A save computes the changed slots, mints blobs first, then writes all tree facts in one graph transaction. A save whose ops net to nothing writes nothing. History is the graph's own transaction log: any past state is the same tree read `as_of_tx`.

## Stores

| Store | Holds |
| :--- | :--- |
| `calliope-db` on `aether` (Postgres) | the `blobs` table, tag mirror rows, the frozen document and revision archives, act-assertion replay ids |
| `chaos` graph (per-tenant scope) | containers, slots, positions, facts, the transaction history |

Tenant scopes are `notes`, `documents`, `comments`, `governance`, `issues` and `threads`; the last four read their scope names from `CALLIOPE_*_SCOPE`. There is no Redis or SeaweedFS use. Kafka topics written: `consciousness` (note writes) and `calliope._ops.calls` (the call witness).

## Identity and access

- ServiceAccount `calliope-sa`; the pod gets its SPIFFE identity from the CSI socket at `/run/spire/agent/public`, and `STELLAR_DB_AUTH=svid` makes each Postgres connection present the current SVID (`internal/pgdb`).
- Write verbs (`create_note`, `delete_note`, `move_blocks`, `restore_note`, `set_properties`, `write_container`) are declared rob-tier `attributed`: a human caller is required. The act gate (`cmd/calliope/actgate.go`, on stellar-core-go `caller`) accepts a waypoint-verified `calliope_write` act assertion (the gate checks the act name and the arguments digest, and spends the `jti` once) or a waypoint-verified human caller.
- `deploy/ouranos/contract.yaml` restricts who may call each write verb; other verbs are open.

## Design decisions visible in the code

- **Blob first, one admit.** Blobs are mint-or-return, so a failed admit leaves only unreferenced blobs, which the census reaps. The graph is never partially written.
- **Position keys compare as raw bytes** (`COLLATE "C"`). `internal/ordkey` is the only place that comparison lives.
- **Delete hides by default.** `delete_note` asserts `suppressed = "true"`; only `purge=true` retracts facts, and the log is never erased.
- **GC needs a complete roster.** `blob_census` reaps only when every tenant graph has reported its held blob ids, across two complete censuses.
- **Capability-gated verbs.** A verb is registered only when its facet exists; a missing facet means the verb is absent, not a silent fallback.
- **The tape is the contract.** `contract/tape/*.json` records the wire behaviour of the original TypeScript build on its fixture backend; Go replayers hold the Go door to it case by case.
- **Body-model prose is history.** The older `sections` table, `supersessions` and `comments_on` were migrated and dropped; see [Body facet](body-facet.md).
