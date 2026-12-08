# Calliope contract tape: format and replay rules

The tape is the frozen wire contract of calliope's TypeScript build, recorded
from that build on its `fixture` backend. A replayer (the Go build's gate) must
follow every rule below; the schema in `tape.schema.json` states the shape.
The Go replayers are `cmd/calliope/replay_test.go` (the rest door) and
`internal/desktop/tape_test.go` (the sidecar door).
Every tape file in this directory except `tape.schema.json` is loaded. One test
per case id.

## Files and cases

A file is `{"door": "rest" | "sidecar", "cases": [...]}`. `door` defaults to
`rest`. `sidecar.json` is the only sidecar file.

A case is `{id, note, env, setup?, steps}`. **Every case runs on a fresh,
empty fixture door**; nothing carries over between cases. Steps run in order
on that one door.

## The fixture a replayer must supply (rest door)

The door is calliope's REST face served on an ephemeral plaintext port
(`STELLAR_REST_PLAINTEXT_PORT=0`), the only listener. Behind it sits an
in-memory backend whose observable rules the tape records:

- **Node tokens.** The n-th `createNode` op ever admitted on the door mints the
  token that is n written as 64 lowercase hex digits (`00..01`, `00..02`, ...).
  The notes root is the first node a fresh door mints, so the first note of a
  case is `00..02` and its born block `00..03`.
- **Transactions.** Every admit that is not refused takes the next transaction
  number, starting at 1 (`tx` in responses, `tx` in container history).
  Container history entries are `{tx, at: null, author: "fixture", note: ""}`.
- **Blobs.** Ids are decimal strings from `"1"`, one per distinct text in
  arrival order (byte-identical text reuses its id; `""` is blob `"1"` on the
  first `create_note`). A dropped blob's id is never reused.
- **Facets present.** Revision store, chaos dial, tag mirror, focus register,
  container facet, consciousness publisher, telemetry producer and witness are
  all wired on every rest case.
- **Search.** No search provider: `search` answers its dark arms.

## Clock

The wall clock is pinned for the whole run to `2026-12-03T12:00:00.000Z`
(`Date` only; timers stay real). Anything the build derives from "now" is
therefore recorded as a literal: the consciousness `date_sent`, a focus
`received_at`, `dissolved_at`, and the witness `ts`, which renders as
`2026-12-03T07:00:00-05:00` (America/New_York). A replayer must pin its clock
to the same instant and render it the same way.

## Steps

A step is exactly one of:

| Step | Effect |
| :-- | :-- |
| `{request, response, emits?}` | send one HTTP request, compare |
| `{focus_message}` | feed the raw JSON to the focus-topic handler: the same fold the Kafka consumer applies (`selection-change`, `pointer-pin`, `pointer-live-clear`), received-at stamped with the pinned clock. No request, no response |
| `{fault: {...}}` | flip a fixture fault knob (below). No request, no response |
| `{chaos: [ops]}` | admit these raw chaos ops on the notes scope directly, as if another writer had acted. Ops are `{op: "createNode", kind, label}` and `{op: "addEdge", from_id, predicate, to_literal, to_node}`; a `label` minted in the batch can be named by `to_node` in the same batch. Mints take tokens from the same counter and the admit takes a transaction number |

### Request

`method`, `path` (the `<<op>>` token is replaced, first occurrence only, by the
`id` of the case's most recent 202 response body), `query` (a map; encoded as
`application/x-www-form-urlencoded`), `headers`, and one of:

- `body`: a JSON value, serialised as JSON. `Content-Type: application/json`
  is added unless `headers` already sets a content type.
- `raw_body`: a string sent verbatim, no default content type.
- neither: no body.

### Response comparison

Compared in both directions (no extra keys, no missing keys):

- `status`: exact.
- `content_type`: the media type only, lowercased, parameters stripped,
  `""` when the response has none.
- `headers`: only this allow-list is read from the response, names lowercased:
  `allow`, `idempotent-replayed`, `preference-applied`,
  `access-control-allow-origin`, `access-control-allow-private-network`,
  `vary`. An absent `headers` means none of them were present.
- `body`: parsed as JSON when the media type contains `json`; if that parse
  fails, or the type is not JSON, the body is the response text as a string.
  Then deep equality (object key order is not significant, array order is).

Success and refusal bodies of tool verbs are the REST adapter's result envelope
(`application/vnd.stellar.result+json`: `{text, structuredContent, isError}`)
when the tool's text differs from its structured form; adapter-level refusals
are `{code, detail}` with `application/json`.

### `$file` and `$metric_names`

- A body that is the single-key object `{"$file": "<path>"}` stands for the
  JSON document in that file, path relative to the repository root. Compared
  as a document (deep equality, no placeholders).
- A body that is `{"$metric_names": [names]}` stands for a Prometheus text
  page: every name must appear in a `# TYPE <name> <kind>` line; other metrics
  are allowed.

### Placeholders

A string value equal to one of these is a typed match instead of a literal.
Any other `<<...>>` string compares literally.

| Placeholder | Matches |
| :-- | :-- |
| `<<hex32>>` | `^[0-9a-f]{32}$` (the random op id) |
| `<<hex64>>` | `^[0-9a-f]{64}$` |
| `<<uuid>>` | `^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$` |
| `<<instant>>` | RFC 3339 instant, `Z` or `+-HH:MM` offset |
| `<<number>>` | a finite JSON number |
| `<<string>>` | a non-empty string |
| `<<ip>>` | IPv4 text, `::ffff:`-mapped IPv4 text, or IPv6 text |
| `<<listener>>` | `plaintext:<port>` |
| `<<any>>` | any present value (unused today; reserved for where nothing else fits) |

Used today: `<<hex32>>` for the op id (ops.json); `<<string>>` for the sidecar
`/health` `root` (a fresh temp directory) and for runtime-specific parse text
(V8's JSON parse message in `detail` / `error`); `<<number>>`, `<<listener>>`
and `<<ip>>` for the witness record's `latency_ms`, `listener` (ephemeral port)
and `peer_ip`.

## Emits (rest door)

Three producers are captured, each by a fake that records
`{topic, key, value}`; `value` is the produced JSON document (`null` for a
tombstone). A Go replayer fakes the same three:

| Producer | Topic | Key | Notes |
| :-- | :-- | :-- | :-- |
| consciousness publisher | `consciousness` | `calliope_notes:<source_id>`; tombstone value `null` | published after a committed note write and after restore; retracted (tombstone) after suppress or purge. Its clock is the pinned instant |
| telemetry producer | `aglaia.writing.deltas.v1` | the event's `nodeId`, else `eventId` | one record per event, in one batch |
| witness sink | `calliope._ops.calls` | `null` | one record per tool call |

- `source_id` is a 63-bit integer written as a raw integer literal on the wire;
  in the tape it is the **decimal string** of the same integer. A replayer
  rewrites `"source_id":<16+ digits>` to a string before comparing.
- **Every rest step carries `emits`** (an empty array where the step produces
  nothing). A rest step with no `emits` key is unrecorded and fails the replay.
- `emits` is the complete ordered list for the step, **except** witness-topic
  records: they are dropped from the actual list unless the step's `emits`
  names at least one witness record (steps marked `"w"` in the generator), in
  which case all records are compared. The door's own records (probes, spec,
  unknown verbs, personal-history refusals) produce no witness record.
- The buffer is cleared before each request. After the response is received
  the replayer **flushes**: it yields to the event loop at least three
  macrotask turns before reading the buffer. Consciousness publishes and
  telemetry sends complete before the HTTP response is written; the witness
  record is queued by a fire-and-forget sink after the call and is delivered
  within a microtask, so the flush is deterministic, not a timeout. A Go
  replayer must read its fake producers' queues after the response and after
  every pending send has finished.

## `env`

Each entry is set in the process environment and returned by the door's
`getenv` for the duration of the case, then restored. `AGLAIA_TAG_SEED` is
unset before every case. Names used: `AGLAIA_TAG_SEED`,
`CALLIOPE_ACT_TRUST_DOMAIN` (default `notusmi.com`),
`STELLAR_PERSONAL_HISTORY_GUARD` (`off` serves non-Rob humans).

## `setup`

- `seed.revisions`, `seed.deltas`: rows imported, in order, into the revision
  store before the first step (`importRevision`, `importDelta`). Shapes are
  `RevisionRow` / `RevisionDeltaRow` in the schema; a repeated id is ignored.
- `faults.telemetry`: the telemetry producer's `send` rejects with
  `Error(<string>)` for the whole case, producing no records. The string
  appears in the verb's `detail` (`backend_unavailable`).
- `state` (sidecar only): `ready` (default), `booting` or `failed`.
  - `ready`: `/health` reports `engine_ports` `{pg: 1, chaos: 2}`.
  - `booting`: `engine_ports` is `null` and the store never becomes ready; only
    `/health` is exercised.
  - `failed`: `engine_ports` is `null`, `ok` is `false`, and the store's ready
    promise rejects with the error text
    `store_error: the engine failed to boot: refused` (the harness injects this
    exact text; it surfaces as a 500 `{error}` on every `/body` call).

## Fault knobs (`{fault: {...}}` steps, rest door)

Each knob stays set until a later fault step changes it. `null` clears it.

| Knob | Effect |
| :-- | :-- |
| `chaos_admit: [violations]` | every later admit is refused: `admitted: false`, nothing minted, `violations` as given. Expectation (`expect`) failures still raise `conflict` first. Surfaces as `admit_refused` |
| `held_blobs: "fail"` | the dial's held-blob report rejects (`wire_error`, `held_blobs: fixture refuses`), so the census is incomplete |
| `jti: "<message>"` | the act-assertion single-use store rejects every claim with `Error(<message>)`; the gate answers 503 `act_assertion_unavailable` and spends nothing |
| `drop_blob: "<id>"` | removes that blob from the blob store: the slot that held it now reads dangling (`dangling: true`, `text` null, `blob_id` unchanged) |

## Sidecar door

`door: "sidecar"`: the desktop sidecar's HTTP server on an ephemeral loopback
port, over a local store whose root is a fresh empty temp directory and whose
graph and blob facets are the same in-memory fixtures (no engine, no pool, no
file watcher). Requests use the same request/response rules. Responses carry
CORS headers (`access-control-allow-origin`, `vary`) which are recorded.
`emits` do not apply. The node tokens of a body's sections are minted by the
same counter (`00..02` for the first section).

## Deliberately not on the tape

- **413 `act_assertion_invalid` "unreadable body"**: needs a request body over
  8 MiB (`MAX_BODY` in the act gate). Excluded on purpose.
- **Cancelling a still-running op**: every fixture call finishes before any
  second request can reach it, so an op can only be cancelled when it is
  already done; the tape records that (DELETE of a finished op answers its
  final state).
- **Styx address resolving to a node**: the fixture assigns no styx addresses
  through the wire; only the not-found side is recorded.
- Sidecar boot (engine payload, ports, handshake line) and the real pg/chaos
  backends: need a bundled Postgres and chaosstore.
