# The desktop search architecture — the ruling

**Status: binding.** Findability master-plan F1, ruled 2026-08-13. Every decision
below carries provenance; none is re-openable at implement time without a new ruling.
F2 (the `search` verb) and every later arm implement THIS page.

## The shape

**Eros is not a service Calliope calls — it is a shape Calliope implements.** One
`search(query, scope)` interface; N ranked-list producers ("arms"); reciprocal-rank
fusion over whatever subset of arms answers. The desktop decomposition:

| Arm | Engine | Runs | Provenance |
| :--- | :--- | :--- | :--- |
| `fts` | Postgres **`tsvector`** in the engine's own database (`internal/desktop/search.go` `local_search`, a stored `to_tsvector('english', …)` column behind a gin index; `websearch_to_tsquery` + `ts_rank` + `ts_headline`) | whenever the engine's pool is up (offline included) | [Claude] |
| `semantic` | none: **permanently dark** — `desktop.Store.Search` always answers `armsDark: ["semantic"]`; no encoder, no ONNX runtime, no model assets ship | never | [Claude] |
| `eros` | **`eros_search`** (bge-m3, hybrid + decay + engagement), through `bus.ErosSearchProvider` (`internal/bus/eros.go`) | when the remote is reachable | [Fable recommended · Claude concurred; pg arm is Eros — Claude, measured] |

The blob store's own full-text index is `blobs_text_fts` (gin over
`to_tsvector('english', text)`, `internal/blobs/schema.go`).

The search types (`SearchHit`, `SearchResponse`, `SearchProvider`, `Mention`) live in the leaf package `internal/search`, so the sidecar binary links them without linking the Kafka client that `internal/bus` carries.

## The fusion — RRF as the degradation mechanism

The Go port ports no rank fusion: the server's `search` verb calls one `search.SearchProvider` (Eros), and the desktop store answers its `fts` arm alone, so fusion over one list is the identity. The envelope below is what both return.

[Claude] Reciprocal-rank fusion over N ranked lists. Its load-bearing property:
**RRF over one list is that list** — rank order passes through unchanged. Degraded
mode is therefore honest *by construction*: no fallback code path, no second-class
mode. A hit ranked by k arms accumulates k reciprocal-rank contributions and appears
once, carrying every ranking arm in its provenance.

The response envelope states fidelity (`contracts/search-hit.md` in spec 032, the
shape F2 implements):

- `hits: SearchHit[]` — `{ id, snippet, score, arms[] }`
- `armsQueried: SearchArm[]` — who answered
- `armsDark: SearchArm[]` — who exists but did not; **the UI names the dark arms**

Decided edge behavior [Default, plan 032]:

- **N=0** (no index yet, remote dark): `hits=[]`, `armsQueried=[]`, `armsDark`
  non-empty — distinguishable from "searched and found nothing".
- **Availability is per-query**, not per-session: an arm that comes back joins the
  next query; nothing latches dark.

## Freshness — the file watcher is the local CQRS

[Claude, TURN 220] Eros stays fresh by Kafka-CQRS; the desktop's equivalent is the
**existing fs watcher**: same role, different bus. Block grain pays the incremental
bill — one edited note moves exactly one `local_search` row (an upsert keyed on the
node path, with its `local_links` rows replaced), so re-indexing an edit is one
statement pair, never a rebuild.

## The measurements that decided the Eros arm (do not re-derive)

```
corpus:  4,524 markdown files · 28.8 MB · ~92,800 paragraph blocks (~75 tokens each)
the pg arm IS Eros — calliope_documents is already indexed there
         (36,432 chunks, 100% embedded)
```

## The prohibitions (inherited, immovable)

1. **No vector index locally.** There is no local semantic arm: the dark arm is
   named, never filled. [Claude]
2. **No second FTS against the remote store.** The pg arm IS Eros —
   `calliope_documents` is already indexed there (36,432 chunks, 100% embedded).
   A third FTS implementation is the programme's measured failure mode. [Claude,
   measured; supersedes Fable Wave 1.1]
3. **Nothing that breaks the sidecar's cross-compile.** The sidecar is the same Go
   code built with `GOOS=windows GOARCH=amd64`; no Rust/tantivy, which would
   break the target or fork the verbs into a second implementation. [Claude, verified]
4. **The local index is never warmed from Eros, and the reverse.** Local and remote
   never sync; a dissolved note is indexed on the other side by that side.
   [Claude]

## What consumes this

- **F2** implements the verb, the local `fts` arm, the fusion, and the envelope.
- **F3/F7** render `armsDark` — the UI *states* degraded fidelity, never hides it.
- **F4** routes the `eros` arm at `eros_search` with a source filter.
- Search is a **Calliope verb** — one interface, both backends, phone included;
  never a Grace-local index. [Fable recommended · Claude concurred]
