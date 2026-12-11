# calliope

Calliope is the prose and body service of the Forge fleet. It stores and serves note and work-node **bodies**: ordered blocks of prose, kept the way git keeps files. Blobs are immutable and deduplicated in Calliope's own Postgres, the tree and its history are facts in the `chaos` graph, and one save is one transaction. Calliope owns every body; `chaos` owns graph structure (parent, status, edges).

The same engine also ships as the Grace desktop sidecar (`calliope-sidecar`, over a bundled PostgreSQL and the `chaosstore` binary). The UI that used to live here moved to `@forge/aglaia`; this repo is service-only. The code is Go: module `git.notusmi.com/rob/calliope`, built by CI alone.

## Where it runs

| Fact | Value |
| :--- | :--- |
| Namespace | `prime` |
| Workload | Deployment `calliope`, one replica, ServiceAccount `calliope-sa` |
| Listener | the REST door on port `8207` (Service port `80` forwards to it). There is no `/mcp` listener. |
| Store | database `calliope` on the `aether` Postgres, authenticated with the pod's SPIFFE SVID |
| Image | `registry.notusmi.com/rob/calliope` |
| Catalog | Component `calliope`, owner `group:default/rob` |

## Who calls it, what it calls

| Direction | Peer | Why |
| :--- | :--- | :--- |
| In | `hades`, `charon` | the gateway and the act-assertion front door for human writes |
| In | `athena`, `demeter`, `glaucus`, `mnemosyne`, `nomos`, `ourea`, `proteus` | read and write verbs |
| Out | `chaos` (`CALLIOPE_CHAOS_REST_URL`) | tree and history facts; graph writes go as one `capture` |
| Out | `themis` (`CALLIOPE_THEMIS_REST_URL`) | graph `admit`, when `CALLIOPE_DIRECT_CAPTURE` is not `on` |
| Out | `eros` (`CALLIOPE_EROS_URL`) | the `search` verb's ranked results |
| Out | Redpanda | the `consciousness` and `aglaia.writing.deltas.v1` topics, and the focus telemetry topic it consumes |

## Next

- [Architecture](architecture.md): components, the save path, stores, identity.
- [Operations](operations.md): deploy, configuration, health, failure modes.
- [Reference](reference.md): the verb and REST surface.
- [Development](development.md): layout, how CI builds and tests, how a change lands.
- [Search architecture](search-architecture.md), [Body facet](body-facet.md), [Consciousness producer](consciousness-producer.md): the standing rulings and the event vocabulary.
