# Architecture

## Components

All source is under `apps/calliope/src/`.

| Module | Role |
| :--- | :--- |
| `mcp/http.ts` | the served entry point: builds the backend, mounts the REST door, starts the witness, consciousness publisher and focus consumer |
| `mcp/main.ts` | stdio MCP entry for local use |
| `mcp/server.ts` | `createServer`: registers each verb, gated by which facets the backend supplied |
| `mcp/rest.ts`, `act-gate.ts`, `act-assertion.ts` | the REST door, and the authorship gate in front of write verbs |
| `mcp/backend.ts` | picks the backend (`pg`, `hades`, `urania`, `fixture`) from the environment |
| `blob-store.ts`, `blob-census.ts` | immutable deduplicated prose blobs, and the mark-and-sweep GC |
| `tree.ts`, `container-write.ts`, `container-read.ts`, `container-move.ts` | the tree vocabulary and the write, read and move paths |
| `chaos-client.ts`, `direct-capture.ts` | the dial to `chaos` and `themis` (`admit`, or a direct `capture`) |
| `tag-store.ts`, `properties.ts`, `note-suppress.ts`, `note-delete.ts` | tags, frontmatter as graph edges, hide and purge |
| `mcp/consciousness-emit.ts`, `note-projection.ts` | one event per note write on the fleet bus |
| `eros-provider.ts` | the search provider behind `search` |
| `local-store.ts`, `local-admit.ts`, `mcp/sidecar.ts`, `mcp/babychaos.ts` | the desktop engine: one local store, in-process admit, bundled Postgres |
| `mcp/migrate*.ts`, `mcp/backfill-*.ts` | operator-run one-off CLIs (see [Operations](operations.md)) |

## The save path

```mermaid
sequenceDiagram
    participant C as Caller
    participant D as REST door
    participant G as Act gate
    participant W as container-write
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

- ServiceAccount `calliope-sa`; the pod gets its SPIFFE identity from the CSI socket at `/run/spire/agent/public`, and `STELLAR_DB_AUTH=svid` makes each Postgres connection present the current SVID.
- Write verbs (`create_note`, `delete_note`, `move_blocks`, `restore_note`, `set_properties`, `write_container`) are declared rob-tier `attributed`: a human caller is required. The act gate accepts a `calliope_write` act-assertion JWT (audience `calliope`, signed through the kairos JWKS, 120 s maximum life, replay-protected by `jti`) or a waypoint-verified human caller.
- `deploy/ouranos/contract.yaml` restricts who may call each write verb; other verbs are open.

## Design decisions visible in the code

- **Blob first, one admit.** Blobs are mint-or-return, so a failed admit leaves only unreferenced blobs, which the census reaps. The graph is never partially written.
- **Position keys compare as raw bytes** (`COLLATE "C"`). `order-key.ts` is the only place that comparison lives.
- **Delete hides by default.** `delete_note` asserts `suppressed = "true"`; only `purge=true` retracts facts, and the log is never erased.
- **GC needs a complete roster.** `blob_census` reaps only when every tenant graph has reported its held blob ids, across two complete censuses.
- **Capability-gated verbs.** A verb is registered only when its facet exists; a missing facet means the verb is absent, not a silent fallback.
- **Body-model prose is history.** The older `sections` table, `supersessions` and `comments_on` were migrated and dropped; see [Body facet](body-facet.md).
