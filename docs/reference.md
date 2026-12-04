# Reference

## Surface

The served surface is the REST door on port `8207`. The machine-readable contract is [`openapi.json`](https://git.notusmi.com/rob/calliope/src/branch/main/openapi.json), also served live at `/openapi.json`. The verb set is pinned by the contract tape (`contract/tape/`) and `internal/verbs` tests (`TestToolsAnswerTheTape`); change it only alongside the plan that licenses it. `openapi.json` is the TypeScript build's document; the Go-served document is held to it semantically with a named allow-list.

## REST routes

Every route is under `/v1/`.

| Route | Verb |
| :--- | :--- |
| `DELETE /write_container` | tree-native save (`write_container`) |
| `DELETE /move_blocks` | move slots between containers |
| `GET /read_container` | ordered blocks of one container |
| `POST /read_containers` | batch read, 1 to 500 containers |
| `GET /container_history` | the container's transactions |
| `DELETE /blob_census` | blob GC (roster-gated) |
| `POST /create_note` | create a note |
| `POST /dissolve_note` | file a dissolved vault note |
| `GET /export_note` | the note with its source YAML |
| `GET /materialize_note` | the note as a file payload |
| `DELETE /set_properties` | a note's frontmatter as graph edges |
| `DELETE /delete_note`, `/delete_note/live` | hide or purge notes; `/live` is the non-dry-run face |
| `POST /restore_note` | undo a suppress |
| `GET /search` | ranked note search |
| `GET /list_by_tag`, `GET /list_tags` | tag findability |
| `GET /copy_reference` | a reference to paste elsewhere |
| `GET /look`, `DELETE /unpin` | attention: what is in focus, and release it |
| `GET /file_revisions`, `GET /file_revisions/repo/{repo}`, `GET /revision_deltas` | the frozen revision archive (read-only) |
| `GET /tag_seed_read` | aglaia's tag-style seed |
| `POST /writing_deltas_ingest` | aglaia's block-op telemetry |
| `GET /_ops/{id}`, `DELETE /_ops/{id}` | state and cancel of an asynchronous call (`Prefer: wait=N` long-polls) |

The HTTP method for a verb follows the door's read, write and dangerous classification, not REST convention; check `openapi.json` before scripting a route.

## Verbs

| Verb | Purpose |
| :--- | :--- |
| `write_container(container, ops \| replacements, slot?, tenant?)` | the one write path: one graph transaction, blob first. Exactly one of `ops` or `replacements` per call; a count miss in `replacements` refuses the whole batch. |
| `move_blocks(from, to, slots, position?, tenant?)` | re-home slots between two containers of one tenant in one transaction |
| `read_container(container, as_of_tx?, facts?)` | ordered blocks; `as_of_tx` reads a past state; the container is a 64-hex token or a styx address |
| `read_containers(containers, texts?, facts?)` | batch read with a `revision` hash per container; unknown ids come back in `missing` |
| `container_history(container)` | the container's transaction list |
| `blob_census()` | mark-and-sweep GC of blobs; reaps only on a complete roster |
| `create_note`, `dissolve_note`, `export_note`, `materialize_note`, `set_properties` | note lifecycle and frontmatter |
| `delete_note(ids[], dry_run = true, purge = false)` | up to 100 notes; the default hides, `purge` retracts facts. Refuses the whole call on a non-Note, an archived note, or a note claimed by another star. |
| `restore_note(ids[])` | retract the suppress marker |
| `search`, `list_tags`, `list_by_tag`, `copy_reference` | findability |
| `look`, `unpin` | attention |
| `file_revisions`, `revision_deltas` | frozen git-for-ideas archive |
| `tag_seed_read`, `writing_deltas_ingest` | aglaia support verbs |

Verbs are registered only when their facet exists. Path-addressed body verbs (`read_body`, `write_body`, `apply_section_ops`, `read_body_revisions`, `read_body_at`) are served only by the desktop sidecar. `look` also needs the containers facet.

## Facts on a slot

An `add` op, and an `update` for `contentHash`, `quotes` and `links`, may carry `facts` written on the slot in the same batch. The predicate set is closed: `authoredBy`, `writtenIn`, `fromCheckpoint`, `quotes`, `links`, `authored`, `writtenAt`, `authorKind`, `signedAs`, `inSeat`, `legacyId`, `spanFrom`, `spanTo`, `turnsDigest` and `contentHash` (computed server-side; a mismatching caller value refuses `bad_args`).

## Binaries

| Binary | Entry | Transport |
| :--- | :--- | :--- |
| `calliope` | `cmd/calliope` | the REST door (what the image runs) |
| `calliope-sidecar` | `cmd/calliope-sidecar` | loopback HTTP for Grace's desktop shell |
| `calliope-payload` | `cmd/calliope-payload` | build tool: assembles the sidecar's Postgres and chaosstore payload |

There is no stdio MCP entry and no importable library surface: everything is under `internal/`.
