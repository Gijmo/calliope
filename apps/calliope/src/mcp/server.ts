import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { z } from "zod";
import {
  enforceInputSchemas,
  RequestLog,
  witnessToolCalls,
  withHeartbeat,
} from "@forge/stellar-core-ts";
import { isAuthoredBy, validateWriteProvenance } from "../types.js";
import type { AuthoredBy, BodyClient } from "../types.js";
import type { RevisionStore } from "../revision-store.js";
import {
  applySectionOps,
  copyReference,
  isCopyReferenceError,
  look,
  unpin,
  readBody,
  readBodyAt,
  readBodyRevisions,
  writeBody,
} from "./tools.js";
import { dissolveContainer } from "../notes-sink.js";
import { registerDeleteVerbs } from "./delete-verbs.js";
import { registerAglaiaVerbs } from "./aglaia-verbs.js";
import type { TelemetryProducerLike } from "../aglaia-ingest.js";
import { suppressedNotes, visible } from "../note-suppress.js";
import {
  frontmatterOf,
  isSetPropertiesError,
  setProperties,
  type PropertyValue,
  withFrontmatter,
} from "../properties.js";
import type { FocusRegister } from "../focus-register.js";
import {
  createNote,
  isCreateNoteError,
  listByTag,
  listTags,
  maybeReconcileInlineTags,
  NOTE_KIND,
} from "./tools.js";
import type { ChaosFacet } from "../chaos-client.js";
import { ChaosClientError, TENANTS } from "../chaos-client.js";
import { NODE_TOKEN_RE, containerRef, nodeToken } from "./inputs.js";
import { isStyx, resolveStyx } from "../styx.js";
import { type ContainerFacet, writeContainer } from "../container-write.js";
import { isPatchError, patchContainer } from "../container-patch.js";
import { PlacementError, fanOutContainers } from "../transclusion.js";
import { containerOps } from "../transclusion-write.js";
import { MoveBlocksError, moveBlocks } from "../container-move.js";
import { SLOT_FACT_PREDICATES, SlotFactError } from "../slot-facts.js";
import type { AuthorKind, NotePublisher } from "./consciousness-emit.js";
import { projectNote } from "./note-projection.js";
import {
  containerHistory,
  READ_CONTAINERS_MAX,
  readContainer,
  readContainers,
} from "../container-read.js";
import { containerBodies } from "../container-body.js";
import { runBlobCensus } from "../blob-census.js";
import type { TagStore } from "../tag-store.js";
import { asDateTime } from "../instant.js";
import { outputSchemaOf } from "./output-schemas.js";
import { refuse, refusalResult } from "../refusal.js";
import type { RefusalResult } from "../refusal.js";
import type { SearchProvider, SearchResponse } from "../search-types.js";

/** A transclusion refusal on the wire. Each code is spelled here, literally,
 *  so the fleet registry (foundry-dies refusal-codes.toml) reads it. */
function placementRefusal(err: PlacementError): RefusalResult {
  switch (err.code) {
    case "has_placements":
      return refuse("has_placements", err.message);
    case "cross_tenant_placement":
      return refuse("cross_tenant_placement", err.message);
    case "not_found":
      return refuse("not_found", err.message);
    case "bad_args":
      return refuse("bad_args", err.message);
  }
}

function structured(result: object): Record<string, unknown> {
  return { ...result };
}

/**
 * A note verb's handle: container_id, else source_path, each counted only
 * when non-empty. Neither is a bad_args refusal (the schema's
 * x-requiredAnyOf), decided before any read.
 */
function noteHandle(
  verb: string,
  container_id: string | undefined,
  source_path: string | undefined,
): {
  refusal?: RefusalResult;
  container_id?: string;
  source_path?: string;
} {
  const id = container_id === "" ? undefined : container_id;
  const path = source_path === "" ? undefined : source_path;
  if (id === undefined && path === undefined) {
    return {
      refusal: refuse(
        "bad_args",
        `${verb} needs a container_id or a source_path`,
      ),
    };
  }
  return {
    ...(id !== undefined ? { container_id: id } : {}),
    ...(path !== undefined ? { source_path: path } : {}),
  };
}

/** Optional extra facets a server can carry beside the body verbs. */
export interface ServerOptions {
  /** Serve the PATH-ADDRESSED body verbs (read_body/write_body/…): the
   *  DESKTOP's loopback surface, engine-backed since F14. The fleet never
   *  passes this — F12 retired the body families from the fleet surface
   *  (the container verbs are the one write path). */
  pathBodies?: boolean;
  /**
   * The revision store (C4). When present, the server additionally registers
   * `file_revisions` + `revision_deltas` — the git-for-ideas archive
   * re-homed from the monolith (frozen history; blob shas stay pointers
   * into the vault's own git repo).
   */
  revisions?: RevisionStore;
  /**
   * The graph-write muscle (C8). When present, the server additionally
   * registers `create_note` — the note-native gated mint on the notes graph.
   */
  chaos?: ChaosFacet;
  /**
   * The tag mirror (C9). With the chaos facet, additionally registers
   * `list_by_tag` + `list_tags` and arms the body-write inline-tag
   * reconcile + create_note's explicit tags.
   */
  tags?: TagStore;
  /**
   * The focus register (028 — "Look At This" F5). When present, the server
   * additionally registers `look` — the attention-pointer read verb. The
   * register itself is written by the focus consumer the boot
   * wires (`focus-register.ts`); the verb only ever reads.
   */
  focus?: FocusRegister;
  /**
   * The search provider (Findability F2). The `search` verb registers on
   * EVERY backend — a backend with no provider answers honest darkness
   * (no arms queried, both local arms dark) rather than hiding the verb;
   * F4 lights the pg backend by routing its provider at Eros.
   */
  search?: SearchProvider;
  /**
   * The container surface (041 F4 — Git for Ideas). When present, the
   * server registers `write_container` — the tree-native save: blob-first,
   * one graph transaction, identical content nets to nothing.
   */
  containers?: ContainerFacet;
  /** Stream of Consciousness pass 4: the index-bus producer the write verbs
   *  publish through after a committed note write. Absent = no publish (and
   *  the boot says so). */
  consciousness?: NotePublisher;
  /** The witness: when present, every `tools/call` this server dispatches
   *  leaves one request record. Installed on the dispatcher before any tool
   *  registers, so a verb added later is covered by construction. */
  witness?: RequestLog | undefined;
  /** aglaia's telemetry producer (Charon parity row 19). When present, the
   *  server registers `writing_deltas_ingest`; `tag_seed_read` registers on
   *  every server. One producer per process, never per request. */
  telemetry?: TelemetryProducerLike | undefined;
}

/** Build a configured MCP server bound to `client`, ready to `connect()`. */
export function createServer(
  client: BodyClient,
  options?: ServerOptions,
): McpServer {
  const server = new McpServer({
    name: "calliope-mcp",
    version: "0.1.0",
  });
  if (options?.witness !== undefined)
    witnessToolCalls(server.server, options.witness);
  enforceInputSchemas(server.server, refuse);

  const hiddenNotes = (): Promise<ReadonlySet<string>> =>
    options?.chaos === undefined
      ? Promise.resolve(new Set<string>())
      : suppressedNotes(options.chaos.dial, options.chaos.scope);

  const consciousness = options?.consciousness;
  const publishNote = async (
    facet: ContainerFacet,
    node: string,
    extras: { authorKind?: AuthorKind } = {},
  ): Promise<void> => {
    if (consciousness === undefined) return;
    try {
      if ((await hiddenNotes()).has(node)) {
        await consciousness.retract(node);
        return;
      }
      const projection = await projectNote(facet, node, extras);
      if (projection !== undefined) await consciousness.publish(projection);
    } catch (err) {
      process.stderr.write(
        `calliope-consciousness: could not project note ${node.slice(0, 16)}: ${err instanceof Error ? err.message : String(err)}\n`,
      );
    }
  };

  const authoredByField = z
    .string()
    .refine(isAuthoredBy, {
      message:
        'authored_by must be "human", "calliope", or a SPIFFE session ' +
        "principal (spiffe://{trust-domain}/session/{uuid}).",
    })
    .optional()
    .describe(
      'Optional write provenance: "human", "calliope", or a SPIFFE session ' +
        "principal (spiffe://{trust-domain}/session/{uuid}). Absent = the " +
        "backend's default.",
    );
  const asAuthor = (v: string | undefined): AuthoredBy | undefined =>
    v !== undefined && isAuthoredBy(v) ? v : undefined;

  const kafkaOffsetField = z
    .number()
    .int()
    .min(0)
    .max(Number.MAX_SAFE_INTEGER)
    .optional()
    .describe(
      "Optional session-log position of this write (the session-turns " +
        "offset). Requires a session-principal authored_by on the same " +
        "call; absent = no session context (stored NULL).",
    );

  const afterBodyWrite = async (nodeId: string): Promise<void> => {
    if (options?.chaos === undefined || options.tags === undefined) {
      return;
    }
    try {
      await maybeReconcileInlineTags(
        client,
        options.chaos.dial,
        options.chaos.scope,
        options.tags,
        nodeId,
      );
    } catch (err) {
      console.error(
        `calliope-mcp: inline-tag reconcile failed for ${nodeId}: ` +
          (err instanceof Error ? err.message : String(err)),
      );
    }
  };

  const tagChaos = options?.chaos;
  const inlineTags = options?.tags;
  const afterContainerWrite = async (
    facet: ContainerFacet,
    container: string,
  ): Promise<{
    tags?: { added: string[]; removed: string[] };
    tags_error?: string;
  }> => {
    if (tagChaos === undefined || inlineTags === undefined) {
      return {};
    }
    try {
      const delta = await maybeReconcileInlineTags(
        containerBodies(facet),
        tagChaos.dial,
        tagChaos.scope,
        inlineTags,
        container,
      );
      return delta === undefined ? {} : { tags: delta };
    } catch (err) {
      const detail = String(err);
      console.error(
        `calliope-mcp: inline-tag reconcile failed for ${container}: ${detail}`,
      );
      return { tags_error: detail };
    }
  };

  if (options?.pathBodies === true) {
    server.registerTool(
      "read_body",
      {
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Read node body",
        description:
          "Resolve a plan node's body — its prose sections, sorted by order key. " +
          "Returns { sections: [{ id, text, orderKey }] }; a node with no body " +
          "returns an empty list.",
        inputSchema: z.strictObject({
          node_id: z.string().describe("The node whose body to read."),
        }),
      },
      async ({ node_id }) => {
        const result = await readBody(client, node_id);
        return {
          content: [
            {
              type: "text",
              text: `${String(result.sections.length)} section(s).`,
            },
          ],
          structuredContent: structured(result),
        };
      },
    );
  }

  if (options?.pathBodies === true) {
    server.registerTool(
      "write_body",
      {
        annotations: {
          readOnlyHint: false,
          destructiveHint: true,
          idempotentHint: false,
        },
        title: "Write node body (LEGACY coarse save)",
        description:
          "LEGACY (F3): the whole-body replace. Prefer the block verbs " +
          "(create_block / update_block / delete_block / split_block / " +
          "merge_block) — they preserve block identity; this replaces every " +
          "block's id in one stroke. Kept for coarse imports and the editor's " +
          "degraded path. Returns { ok, count }.",
        inputSchema: z
          .strictObject({
            node_id: z.string().describe("The node whose body to replace."),
            sections: z
              .array(
                z
                  .strictObject({
                    text: z.string().describe("The section's prose."),
                  })
                  .describe("One section."),
              )
              .describe("The new sections, in display order."),
            authored_by: authoredByField,
            kafka_offset: kafkaOffsetField,
          })
          .meta({ dependentRequired: { kafka_offset: ["authored_by"] } }),
      },
      async ({ node_id, sections, authored_by, kafka_offset }) => {
        validateWriteProvenance(asAuthor(authored_by), kafka_offset);
        const result = await writeBody(
          client,
          node_id,
          sections,
          asAuthor(authored_by),
          kafka_offset,
        );
        await afterBodyWrite(node_id);
        return {
          content: [
            { type: "text", text: `Saved ${String(result.count)} section(s).` },
          ],
          structuredContent: structured(result),
        };
      },
    );
  }

  if (options?.pathBodies === true) {
    server.registerTool(
      "apply_section_ops",
      {
        annotations: {
          readOnlyHint: false,
          destructiveHint: true,
          idempotentHint: false,
        },
        title: "Apply block-grain section ops",
        description:
          "A11: apply the editor's block-op batch in ONE transaction — add " +
          "(caller-minted fractional order_key), update (copy-on-write, key " +
          "kept unless order_key is supplied), delete, reorder. ALL ops apply " +
          "or none; a stale section_id rejects the whole batch " +
          "(stale_section) — the compare-before-write race backstop. Returns " +
          "{ sections, applied } (applied aligned to the ops array).",
        inputSchema: z
          .strictObject({
            node_id: z.string().describe("The node whose body the ops target."),
            ops: z
              .array(
                z
                  .discriminatedUnion("op", [
                    z.strictObject({
                      op: z.literal("add").describe("Mint a section."),
                      text: z.string().describe("The new block's prose."),
                      order_key: z
                        .string()
                        .min(1)
                        .describe(
                          "Caller-minted fractional key (between neighbors).",
                        ),
                    }),
                    z.strictObject({
                      op: z.literal("update").describe("Rewrite a section."),
                      section_id: z
                        .string()
                        .describe("The section to rewrite."),
                      text: z.string().describe("The section's new prose."),
                      order_key: z
                        .string()
                        .min(1)
                        .optional()
                        .describe(
                          "Optional new key (an edit+move in one gesture).",
                        ),
                    }),
                    z.strictObject({
                      op: z.literal("delete").describe("Remove a section."),
                      section_id: z.string().describe("The section to remove."),
                    }),
                    z.strictObject({
                      op: z.literal("reorder").describe("Move a section."),
                      section_id: z.string().describe("The section to move."),
                      order_key: z
                        .string()
                        .min(1)
                        .describe(
                          "The new fractional key (between neighbors).",
                        ),
                    }),
                  ])
                  .meta({ type: "object" })
                  .describe("One op: add, update, delete or reorder."),
              )
              .min(1)
              .describe(
                "The op batch, in apply order; at most one op per section.",
              ),
            authored_by: authoredByField,
            kafka_offset: kafkaOffsetField,
          })
          .meta({ dependentRequired: { kafka_offset: ["authored_by"] } }),
      },
      async ({ node_id, ops, authored_by, kafka_offset }) => {
        validateWriteProvenance(asAuthor(authored_by), kafka_offset);
        const result = await applySectionOps(
          client,
          node_id,
          ops,
          asAuthor(authored_by),
          kafka_offset,
        );
        await afterBodyWrite(node_id);
        return {
          content: [
            {
              type: "text",
              text: `Applied ${String(ops.length)} op(s); body now ${String(
                result.sections.length,
              )} section(s).`,
            },
          ],
          structuredContent: structured(result),
        };
      },
    );
  }

  if (options?.pathBodies === true) {
    server.registerTool(
      "read_body_revisions",
      {
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "List a body's revisions",
        description:
          "List a plan node body's stored write-events (copy-on-write lineage), " +
          "newest first — each coarse save and each single-section edit is one " +
          "event. Returns { revisions: [{ revision, kind, authoredBy, " +
          "sections }] }. Read-only.",
        inputSchema: z.strictObject({
          node_id: z.string().describe("The node whose history to list."),
          limit: z
            .number()
            .int()
            .positive()
            .optional()
            .describe("Max events to return (default 50, newest first)."),
        }),
      },
      async ({ node_id, limit }) => {
        const result = await readBodyRevisions(client, node_id, limit);
        return {
          content: [
            {
              type: "text",
              text: `${String(result.revisions.length)} revision(s).`,
            },
          ],
          structuredContent: structured(result),
        };
      },
    );
  }

  if (options?.pathBodies === true) {
    server.registerTool(
      "read_body_at",
      {
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Read a body at a revision",
        description:
          "Reconstruct a plan node's body as it stood at a write-event returned " +
          "by read_body_revisions. Returns { revision, sections }; a revision " +
          "predating the body returns an empty list. Read-only.",
        inputSchema: z.strictObject({
          node_id: z.string().describe("The node whose body to reconstruct."),
          revision: z
            .string()
            .describe("The write-event timestamp (from read_body_revisions)."),
        }),
      },
      async ({ node_id, revision }) => {
        const result = await readBodyAt(client, node_id, revision);
        return {
          content: [
            {
              type: "text",
              text: `${String(result.sections.length)} section(s) at ${result.revision}.`,
            },
          ],
          structuredContent: structured(result),
        };
      },
    );
  }

  server.registerTool(
    "search",
    {
      outputSchema: outputSchemaOf("search"),
      annotations: {
        readOnlyHint: true,
        destructiveHint: false,
        idempotentHint: true,
      },
      title: "Search bodies",
      description:
        "Findability F2: search(query, scope) — ranked hits with snippets " +
        "over the backend's corpus, RRF-fused across the available arms " +
        "(full-text, semantic, remote). Returns { hits: [{ id, snippet, " +
        "score, arms }], armsQueried, armsDark } — a dark arm is NAMED, " +
        "never hidden; no arms queried + arms dark means the backend has " +
        "no search provider (or no index yet), distinct from zero matches.",
      inputSchema: z.strictObject({
        query: z.string().min(1).describe("The search phrase."),
        scope: z
          .string()
          .optional()
          .describe(
            "Root-relative subtree prefix to restrict to; absent = everything.",
          ),
        k: z
          .number()
          .int()
          .min(1)
          .max(100)
          .optional()
          .describe("Max hits to return (default 20)."),
      }),
    },
    async ({ query, scope, k }) => {
      const provider = options?.search;
      const result: SearchResponse =
        provider === undefined
          ? { hits: [], armsQueried: [], armsDark: ["fts", "semantic"] }
          : await provider.search(query, scope, k);
      result.hits = visible(result.hits, await hiddenNotes(), (h) => h.id);
      const darkNote =
        result.armsDark.length > 0
          ? ` (dark: ${result.armsDark.join(", ")})`
          : "";
      return {
        content: [
          {
            type: "text",
            text: `${String(result.hits.length)} hit(s)${darkNote}.`,
          },
        ],
        structuredContent: structured(result),
      };
    },
  );

  if (options?.pathBodies === true) {
    server.registerTool(
      "has_body",
      {
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Bulk prose-presence",
        description:
          "Findability F10: active-block counts for a whole extent in ONE " +
          "call — the browse list badges without N per-node reads (footgun " +
          "#5). Returns { present: [{ node_id, blocks }] }; ids with no body " +
          "are absent from the list. Bounded: at most 2048 ids per call.",
        inputSchema: z.strictObject({
          node_ids: z
            .array(z.string().describe("A node id."))
            .min(1)
            .max(2048)
            .describe("The extent to check (bounded at 2048 ids)."),
        }),
      },
      async ({ node_ids }) => {
        const counts = await client.hasBody(node_ids);
        const present = [...counts.entries()].map(([node_id, blocks]) => ({
          node_id,
          blocks,
        }));
        return {
          content: [
            {
              type: "text",
              text: `${String(present.length)} of ${String(node_ids.length)} carry prose.`,
            },
          ],
          structuredContent: structured({ present }),
        };
      },
    );
  }

  const revisions = options?.revisions;
  if (revisions !== undefined) {
    server.registerTool(
      "file_revisions",
      {
        outputSchema: outputSchemaOf("file_revisions"),
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Read the file-revision archive",
        description:
          "FROZEN ARCHIVE (F7 scoping): the git-for-ideas record re-homed " +
          "from phdb — read-only history, never a live write surface: " +
          "revisions by file_path / repo / id, newest first. Blob shas are " +
          "pointers into the vault's git repo. Returns { revisions: [...] }.",
        inputSchema: z.strictObject({
          id: z.number().int().optional().describe("A single revision id."),
          file_path: z
            .string()
            .optional()
            .describe("Vault-relative path filter."),
          repo: z.string().optional().describe("Repo filter."),
          limit: z
            .number()
            .int()
            .positive()
            .optional()
            .describe("Row cap (default 50)."),
        }),
      },
      async ({ id, file_path, repo, limit }) => {
        const rows = await revisions.revisions({
          ...(id !== undefined ? { id } : {}),
          ...(file_path !== undefined ? { file_path } : {}),
          ...(repo !== undefined ? { repo } : {}),
          ...(limit !== undefined ? { limit } : {}),
        });
        return {
          content: [
            { type: "text", text: `${String(rows.length)} revision(s).` },
          ],
          structuredContent: {
            revisions: rows.map((row) => ({
              ...row,
              summary_generated_at: asDateTime(row.summary_generated_at),
              captured_at: asDateTime(row.captured_at),
            })),
          },
        };
      },
    );

    server.registerTool(
      "revision_deltas",
      {
        outputSchema: outputSchemaOf("revision_deltas"),
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Read a revision's triple deltas",
        description:
          "FROZEN ARCHIVE (F7 scoping): the frontmatter/link evolution " +
          "record for one revision — " +
          "denormalized (subject, predicate, object) labels, in stored " +
          "order. Returns { deltas: [...] }.",
        inputSchema: z.strictObject({
          revision_id: z
            .number()
            .int()
            .describe("The revision whose deltas to read."),
        }),
      },
      async ({ revision_id }) => {
        const rows = await revisions.deltasFor(revision_id);
        return {
          content: [{ type: "text", text: `${String(rows.length)} delta(s).` }],
          structuredContent: { deltas: rows },
        };
      },
    );
  }

  if (options?.focus !== undefined && options.containers !== undefined) {
    const register = options.focus;
    const bodies = containerBodies(options.containers);
    server.registerTool(
      "look",
      {
        outputSchema: outputSchemaOf("look"),
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Read the focus register",
        description:
          "028/F5: the attention pointer — the current focus Rob's editor " +
          "last emitted (a capture-time-resolved block pointer), with an " +
          "honest drift verdict against the live block: none / drifted " +
          "(current_text included) / gone. No focus yet answers " +
          "{ focus: null }, not an error. Reading never mutates.",
        inputSchema: z.strictObject({}),
      },
      async () => {
        const result = await look(bodies, register, await hiddenNotes());
        return {
          content: [
            {
              type: "text",
              text:
                (result.focus === null
                  ? "no focus"
                  : `${result.focus.pointer.node} · ${result.focus.pointer.section} · drift: ${result.focus.drift}`) +
                ` · ${String(result.pins.length)} pin(s)`,
            },
          ],
          structuredContent: structured(result),
        };
      },
    );
  }

  if (options?.focus !== undefined) {
    const register = options.focus;
    server.registerTool(
      "unpin",
      {
        outputSchema: outputSchemaOf("unpin"),
        annotations: {
          readOnlyHint: false,
          destructiveHint: true,
          idempotentHint: true,
        },
        title: "Remove one pin",
        description:
          "029/F6: clear one deliberate pin by its pin_id (as answered in " +
          "look's pins[]). The conversational 'clear pin 2'. Unknown id " +
          "answers a not_found refusal; live focus is untouched.",
        inputSchema: z.strictObject({
          pin_id: z.string().min(1).describe("The pin to remove."),
        }),
      },
      ({ pin_id }) => {
        const result = unpin(register, pin_id);
        if ("code" in result) return Promise.resolve(refusalResult(result));
        return Promise.resolve({
          content: [{ type: "text", text: `unpinned ${result.pin_id}` }],
          structuredContent: structured(result),
        });
      },
    );
  }

  if (options?.chaos !== undefined && options.containers !== undefined) {
    const { dial, scope } = options.chaos;
    const bodies = containerBodies(options.containers);

    server.registerTool(
      "dissolve_note",
      {
        outputSchema: outputSchemaOf("dissolve_note"),
        annotations: {
          readOnlyHint: false,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Dissolve — promote one container into the constellation",
        description:
          "F9: per-note promotion, human-chosen (the inversion that retired " +
          "C6's bulk sweep). Lands the container's blocks as ONE generation " +
          "on its note (identity = source_path, the F6 key), reconciles the " +
          "provenance attributes and materialises inline tags as hasTag " +
          "edges. Identical content is a no-op; changed content is a " +
          "superseding generation — history keeps the old (last-write-wins " +
          "under append-only history). Returns { node_id, created, " +
          "generation }.",
        inputSchema: z.strictObject({
          source_path: z
            .string()
            .min(1)
            .describe("The container's local path — its stable identity."),
          blocks: z
            .array(
              z
                .strictObject({
                  text: z.string().describe("The block's prose."),
                })
                .describe("One block."),
            )
            .describe("The container's blocks, in display order."),
          title: z.string().optional().describe("The display title."),
          source_kind: z
            .string()
            .optional()
            .describe("Capture-kind provenance (default vault-note)."),
          schema_type: z
            .string()
            .optional()
            .describe(
              "The note_type provenance (Plan, Note, …) — the attribute " +
                "typed queries key on (F10).",
            ),
          file_path: z
            .string()
            .optional()
            .describe("The source's absolute path provenance."),
          mtime: z.string().optional().describe("Local modified time."),
          ctime: z.string().optional().describe("Local created time."),
          raw_hash: z
            .string()
            .optional()
            .describe("The local file's content hash (default: derived)."),
        }),
      },
      async ({
        source_path,
        blocks,
        title,
        source_kind,
        schema_type,
        file_path,
        mtime,
        ctime,
        raw_hash,
      }) => {
        const result = await dissolveContainer(
          bodies,
          dial,
          scope,
          options.tags,
          {
            source_path,
            blocks: blocks.map((b) => b.text),
            ...(title !== undefined ? { title } : {}),
            ...(source_kind !== undefined ? { source_kind } : {}),
            ...(schema_type !== undefined ? { schema_type } : {}),
            ...(file_path !== undefined ? { file_path } : {}),
            ...(mtime !== undefined ? { mtime } : {}),
            ...(ctime !== undefined ? { ctime } : {}),
            ...(raw_hash !== undefined ? { raw_hash } : {}),
          },
        );
        if (
          result.generation !== "nooped" &&
          options.containers !== undefined
        ) {
          await publishNote(options.containers, result.node_id, {
            authorKind: "human",
          });
        }
        return {
          content: [
            {
              type: "text",
              text: `Dissolved ${source_path} -> note ${result.node_id} (${result.generation}).`,
            },
          ],
          structuredContent: structured(result),
        };
      },
    );

    server.registerTool(
      "export_note",
      {
        outputSchema: outputSchemaOf("export_note"),
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Export a container to markdown (one-way)",
        description:
          "F14 (the A5 fork closes): project a container's blocks to clean " +
          "markdown for git and grep — blocks byte-verbatim, in order, " +
          "joined with the dialect's block separator. Markdown is an " +
          "EXPORT here, never the interchange format or the source of " +
          "truth. Handle: container_id, or source_path (the note's " +
          "identity name). Returns { container_id, markdown, block_count }; " +
          "a miss is a not_found refusal.",
        inputSchema: z
          .strictObject({
            container_id: z
              .string()
              .optional()
              .describe("The note's node id; this or source_path."),
            source_path: z
              .string()
              .optional()
              .describe("The note's identity path (resolves by name)."),
          })
          .meta({ "x-requiredAnyOf": [["container_id"], ["source_path"]] }),
      },
      async ({ container_id, source_path }) => {
        const handle = noteHandle("export_note", container_id, source_path);
        if (handle.refusal !== undefined) return handle.refusal;
        let nodeId = handle.container_id;
        if (nodeId === undefined && handle.source_path !== undefined) {
          const [hit] = await dial.findByName("Note", handle.source_path);
          nodeId = hit;
        }
        const miss = (detail: string) => refuse("not_found", detail);
        if (nodeId === undefined) {
          return miss(handle.source_path ?? "");
        }
        const body = await bodies.readBody(nodeId);
        if (body.length === 0) {
          return miss(nodeId);
        }
        const markdown = withFrontmatter(
          body.map((s) => s.text).join("\n\n"),
          frontmatterOf(await dial.edges(nodeId)),
        );
        const result = {
          container_id: nodeId,
          markdown,
          block_count: body.length,
        };
        return {
          content: [
            {
              type: "text",
              text: `${String(body.length)} block(s), ${String(markdown.length)} chars.`,
            },
          ],
          structuredContent: structured(result),
        };
      },
    );

    server.registerTool(
      "materialize_note",
      {
        outputSchema: outputSchemaOf("materialize_note"),
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Materialize — land a remote container locally",
        description:
          "F9: the inverse of Dissolve — one read serving everything the " +
          "local window needs to write the file: the blocks in order, the " +
          "tags, and the provenance attributes. Handle: container_id, or " +
          "source_path (the note's identity name). A miss is a " +
          "not_found refusal.",
        inputSchema: z
          .strictObject({
            container_id: z
              .string()
              .optional()
              .describe("The note's node id; this or source_path."),
            source_path: z
              .string()
              .optional()
              .describe("The note's identity path (resolves by name)."),
          })
          .meta({ "x-requiredAnyOf": [["container_id"], ["source_path"]] }),
      },
      async ({ container_id, source_path }) => {
        const handle = noteHandle(
          "materialize_note",
          container_id,
          source_path,
        );
        if (handle.refusal !== undefined) return handle.refusal;
        let nodeId = handle.container_id;
        if (nodeId === undefined && handle.source_path !== undefined) {
          const [hit] = await dial.findByName("Note", handle.source_path);
          nodeId = hit;
        }
        const edges = nodeId === undefined ? [] : await dial.edges(nodeId);
        if (nodeId === undefined || edges.length === 0) {
          return refuse(
            "not_found",
            handle.container_id ?? handle.source_path ?? "",
          );
        }
        const body = await bodies.readBody(nodeId);
        const tags = edges
          .filter((e) => e.predicate === "hasTag" && !e.isNode)
          .map((e) => e.value);
        const PROVENANCE = [
          "source_path",
          "raw_hash",
          "source_kind",
          "mtime",
          "ctime",
          "title",
          "schema_type",
          "file_path",
          "dissolved_at",
        ];
        const provenance: Record<string, string> = {};
        for (const e of edges) {
          if (!e.isNode && PROVENANCE.includes(e.predicate)) {
            provenance[e.predicate] = e.value;
          }
        }
        const fm = frontmatterOf(edges);
        const result = {
          container_id: nodeId,
          ...(fm !== null ? { frontmatter: fm } : {}),
          blocks: body.map((s) => ({
            id: s.id,
            text: s.text,
            orderKey: s.orderKey,
          })),
          tags,
          provenance,
        };
        return {
          content: [
            {
              type: "text",
              text: `${String(result.blocks.length)} block(s), ${String(tags.length)} tag(s).`,
            },
          ],
          structuredContent: structured(result),
        };
      },
    );
  }

  if (options?.chaos !== undefined) {
    const { dial, scope } = options.chaos;

    server.registerTool(
      "create_note",
      {
        outputSchema: outputSchemaOf("create_note"),
        annotations: {
          readOnlyHint: false,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Create a note (the note-native mint)",
        description:
          "C8: mint a Note-kind identity node on the notes graph through the " +
          "gated two-admit path (createNode, then hasName/hasType/parent " +
          "edges), auto-parenting to the invisible 'Notes' root when no " +
          "parent is named — orphan-safe, idempotent on (Note, title), with " +
          "heal-on-reuse for interrupted mints. tags[] is accepted and " +
          "forward-carried (the hasTag write is C9's). Returns {node_id, " +
          "created}; refusals (bad_args / " +
          "admit_refused / suppressed_exists — the title " +
          "belongs to a suppressed note, whose id it names; restore_note " +
          "brings it back).",
        inputSchema: z.strictObject({
          title: z
            .string()
            .min(1)
            .describe("The note's title — its graph name AND idempotency key."),
          parent: z
            .string()
            .regex(NODE_TOKEN_RE)
            .optional()
            .describe(
              "Parent node token; omitted, the note parents to the ensured " +
                "'Notes' root.",
            ),
          tags: z
            .array(z.string().describe("One tag."))
            .optional()
            .describe(
              "Explicit tags (e.g. folder-derived) — validated here, written " +
                "as hasTag edges by C9.",
            ),
          type: z
            .string()
            .regex(/^[A-Za-z][A-Za-z0-9_-]*$/)
            .default(NOTE_KIND)
            .describe("The hasType edge; the node kind stays Note."),
        }),
      },
      async ({ title, parent, tags, type }) => {
        const result = await createNote(
          dial,
          scope,
          {
            title,
            ...(parent !== undefined ? { parent } : {}),
            ...(tags !== undefined ? { tags } : {}),
            type,
          },
          options.tags,
          options.containers?.blobs,
        );
        if (isCreateNoteError(result)) return refusalResult(result);
        return {
          content: [
            {
              type: "text",
              text: `note ${result.node_id} (${result.created ? "created" : "existing"})`,
            },
          ],
          structuredContent: structured({
            node_id: result.node_id,
            created: result.created,
          }),
        };
      },
    );

    server.registerTool(
      "copy_reference",
      {
        outputSchema: outputSchemaOf("copy_reference"),
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Compound copy-reference",
        description:
          "024/F1: the compound reference for a note — a human-readable " +
          "wikilink plus the resolvable address, `[[<title>]] (<node id>)`. " +
          "The title is the node's graph name; the id half is the full node " +
          "token (the address of record — resolvable by read_body et al.). " +
          "Unknown node → a not_found refusal.",
        inputSchema: z.strictObject({
          node_id: z
            .string()
            .describe("The note whose compound reference to mint."),
        }),
      },
      async ({ node_id }) => {
        const result = await copyReference(dial, node_id);
        if (isCopyReferenceError(result)) return refusalResult(result);
        return {
          content: [{ type: "text", text: result.compound }],
          structuredContent: structured(result),
        };
      },
    );

    const facet = options.containers;
    registerDeleteVerbs(server, dial, scope, options.tags, {
      retract: async (node) => {
        await consciousness?.retract(node);
      },
      publish: async (node) => {
        if (facet !== undefined) await publishNote(facet, node);
      },
    });
  }

  if (options?.chaos !== undefined && options.tags !== undefined) {
    const { dial, scope } = options.chaos;
    const tagStore = options.tags;
    server.registerTool(
      "list_by_tag",
      {
        outputSchema: outputSchemaOf("list_by_tag"),
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Notes carrying a tag",
        description:
          "C9: the server-side tag slice — the notes-graph nodes carrying " +
          "hasTag == the (lowercase-normalized) tag, over the graph's indexed " +
          "point lookup, suppressed notes left out unless include_suppressed. " +
          "Returns {tag, node_ids}.",
        inputSchema: z.strictObject({
          tag: z
            .string()
            .min(1)
            .describe("The tag (with or without the leading #)."),
          include_suppressed: z
            .boolean()
            .optional()
            .describe(
              "Default false. true also lists suppressed notes (a tag " +
                "rename must reach them).",
            ),
        }),
      },
      async ({ tag, include_suppressed }) => {
        const result = await listByTag(
          dial,
          scope,
          tag,
          include_suppressed === true,
        );
        return {
          content: [
            {
              type: "text",
              text: `${String(result.node_ids.length)} note(s) carry ${result.tag}.`,
            },
          ],
          structuredContent: structured(result),
        };
      },
    );

    server.registerTool(
      "list_tags",
      {
        outputSchema: outputSchemaOf("list_tags"),
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "The distinct tag set",
        description:
          "C9: every tag Calliope has written, with carrier counts — the " +
          "picker's chip source. Suppressed notes are not counted. Returns " +
          "{tags: [{tag, count}]}.",
        inputSchema: z.strictObject({}),
      },
      async () => {
        const result = await listTags(tagStore, await hiddenNotes());
        return {
          content: [
            { type: "text", text: `${String(result.tags.length)} tag(s).` },
          ],
          structuredContent: structured(result),
        };
      },
    );

    const propertyValue = z
      .strictObject({
        literal: z
          .string()
          .optional()
          .describe("A literal value; this or node."),
        node: nodeToken(
          "A node token (a resolved wikilink); this or literal.",
        ).optional(),
      })
      .refine((v) => (v.literal === undefined) !== (v.node === undefined), {
        message: "send exactly one of literal or node",
      })
      .transform((v): PropertyValue =>
        v.node !== undefined ? { node: v.node } : { literal: v.literal ?? "" },
      )
      .meta({ "x-requiredOneOfKeys": [["literal"], ["node"]] })
      .describe("One value: {literal} or {node}.");
    server.registerTool(
      "set_properties",
      {
        outputSchema: outputSchemaOf("set_properties"),
        annotations: {
          readOnlyHint: false,
          destructiveHint: true,
          idempotentHint: true,
        },
        title: "Set a note's properties (frontmatter as edges)",
        description:
          "Land a note's frontmatter on the graph: each named predicate's " +
          "values become exactly the given set (literals, or node tokens for " +
          "resolved wikilinks); unnamed predicates are untouched. tags[] " +
          "ride the C9 explicit tag path; frontmatter is the source YAML, " +
          "kept verbatim as one literal so export_note can reproduce it. " +
          "retract:true removes exactly the named values (the revert form). " +
          "Idempotent — a re-run is a read. Returns {node_id, added, " +
          "removed, tags_added, tags_removed, tags_skipped, tx?}; refusals " +
          "are not_a_note / bad_args / admit_refused. Works on any node of kind " +
          "Note whatever its hasType (Note, Law, Governance, ...); tags[] " +
          "only land for hasType=Note and are otherwise reported in tags_skipped.",
        inputSchema: z.strictObject({
          container_id: z
            .string()
            .regex(NODE_TOKEN_RE)
            .describe("The note's node token."),
          properties: z
            .array(
              z
                .strictObject({
                  predicate: z
                    .string()
                    .min(1)
                    .describe("The predicate (frontmatter key)."),
                  values: z
                    .array(propertyValue)
                    .describe("The predicate's whole value set."),
                })
                .describe("One predicate and its values."),
            )
            .optional()
            .describe("predicate → values; a node value is a 64-hex token."),
          tags: z
            .array(z.string().describe("One tag."))
            .optional()
            .describe("Explicit tags."),
          frontmatter: z
            .string()
            .optional()
            .describe("The source YAML (between the fences), verbatim."),
          retract: z
            .boolean()
            .optional()
            .describe("Remove exactly the named values instead of setting."),
        }),
      },
      async (args) => {
        const result = await setProperties(dial, scope, tagStore, args);
        if (isSetPropertiesError(result)) return refusalResult(result);
        return {
          content: [
            {
              type: "text",
              text:
                `+${String(result.added.length)} -${String(result.removed.length)} edge(s), ` +
                `+${String(result.tags_added.length)} -${String(result.tags_removed.length)} tag(s).`,
            },
          ],
          structuredContent: structured(result),
        };
      },
    );
  }

  if (options?.containers !== undefined) {
    const facet = options.containers;
    const slotField = nodeToken("The block slot's 64-hex token.");
    const factsField = z
      .array(
        z
          .strictObject({
            predicate: z
              .string()
              .describe(
                `Closed set (${SLOT_FACT_PREDICATES.join(", ")}), checked ` +
                  "server-side: anything else refuses bad_args. Node-valued (authoredBy, writtenIn, " +
                  "fromCheckpoint, quotes, links, authored) take node OR " +
                  "literal (quotes: a JSON-object string with session_uuid, " +
                  "seq, ts, sha is checked); writtenAt (instant), " +
                  "authorKind, signedAs, inSeat, legacyId (digits), " +
                  "contentHash take a literal. quotes, links and authored " +
                  "repeat; a read answers them sorted by value, not in " +
                  "write order (put an ordinal in the literal to keep one).",
              ),
            node: z
              .string()
              .regex(NODE_TOKEN_RE)
              .optional()
              .describe("An existing node's 64-hex token."),
            literal: z
              .string()
              .min(1)
              .optional()
              .describe(
                "A literal — the placeholder where the node does not exist " +
                  "yet (a persona name, session uuid, URL, ...). contentHash: " +
                  "optional sha256 hex of the text, checked server-side.",
              ),
            dtype: z
              .string()
              .optional()
              .describe(
                "writtenAt only: instant (default) or wallclock; checked " +
                  "server-side.",
              ),
          })
          .describe("One fact on the slot: node or literal, not both."),
      )
      .min(1)
      .optional()
      .describe(
        "Facts written on the slot in the SAME batch. On update only " +
          "contentHash (replaced), quotes, links and authored (added) are allowed.",
      );
    const containerOpField = z
      .discriminatedUnion("op", [
        z
          .strictObject({
            op: z
              .literal("add")
              .describe(
                "Add a block: send text (a new blob) OR ref (a placement of " +
                  "an existing block), exactly one.",
              ),
            text: z.string().optional().describe("The new block's prose."),
            ref: z
              .string()
              .regex(NODE_TOKEN_RE)
              .optional()
              .describe(
                "Place an existing block instead of new text: the origin " +
                  "slot's 64-hex token. Reads resolve through it; an edit " +
                  "through the placement rewrites the origin, so every " +
                  "placement changes. The origin must hold content (not_found " +
                  "otherwise; a placement is refused bad_args: no chains). " +
                  "Cross-tenant refuses cross_tenant_placement " +
                  "(placement-policy.ts). No facts.",
              ),
            position: z
              .string()
              .min(1)
              .describe(
                "Fractional order key (bytewise order; client-minted).",
              ),
            facts: factsField,
          })
          .meta({ "x-requiredOneOf": [["text"], ["ref"]] }),
        z.strictObject({
          op: z
            .literal("update")
            .describe(
              "Rewrite a block's prose. On a placement it rewrites the " +
                "origin (oldBlobId is the origin's, as read).",
            ),
          slot: slotField,
          oldBlobId: z
            .string()
            .min(1)
            .describe("The blob the slot holds now (compare-before-write)."),
          text: z.string().describe("The block's new prose."),
          facts: factsField,
        }),
        z.strictObject({
          op: z.literal("reorder").describe("Move a block."),
          slot: slotField,
          oldPosition: z
            .string()
            .min(1)
            .describe("The slot's position now (compare-before-write)."),
          position: z.string().min(1).describe("The new fractional order key."),
        }),
        z.strictObject({
          op: z
            .literal("remove")
            .describe(
              "Remove a block. On a placement only the placement goes; an " +
                "origin that still has placements refuses has_placements " +
                'unless placements is "orphan".',
            ),
          slot: slotField,
          position: z.string().min(1).describe("The slot's position now."),
          blobId: z
            .string()
            .describe(
              "The blob the slot holds now (a placement: its origin's, as " +
                'read; "" for a dangling placement).',
            ),
          placements: z
            .literal("orphan")
            .optional()
            .describe(
              "Removing an origin with placements: leave them dangling " +
                "(each keeps its ref and reads dangling).",
            ),
        }),
      ])
      .meta({ type: "object" })
      .describe("One op: add, update, reorder or remove.");
    server.registerTool(
      "write_container",
      {
        outputSchema: outputSchemaOf("write_container"),
        annotations: {
          readOnlyHint: false,
          destructiveHint: true,
          idempotentHint: false,
        },
        title: "Write a container (one graph transaction)",
        description:
          "Save a container as ONE graph transaction. Send EITHER ops " +
          "(add/update/reorder/remove; identical content nets out) OR " +
          "replacements (literal, case-sensitive find/replace applied " +
          "server-side in order, optionally to one slot; any expected_count " +
          "miss refuses the whole batch as count_mismatch, nothing written). " +
          "Returns noop, the tx and, for replacements, the counts.",
        inputSchema: z
          .strictObject({
            container: z
              .string()
              .regex(NODE_TOKEN_RE)
              .describe("The container node's 64-hex token."),
            ops: z
              .array(containerOpField)
              .min(1)
              .optional()
              .describe("The op batch, in apply order; this or replacements."),
            slot: z
              .string()
              .regex(NODE_TOKEN_RE)
              .optional()
              .describe("With replacements: patch this block only."),
            replacements: z
              .array(
                z
                  .strictObject({
                    find: z
                      .string()
                      .min(1)
                      .describe("The literal text to find (case-sensitive)."),
                    replace: z.string().describe("Its replacement."),
                    expected_count: z
                      .number()
                      .int()
                      .min(0)
                      .describe(
                        "How many matches must exist, or none is written.",
                      ),
                  })
                  .describe("One find/replace."),
              )
              .min(1)
              .optional()
              .describe("Find/replace pairs, applied in order; this or ops."),
            tenant: z.enum(TENANTS).optional().describe("Default: notes."),
          })
          .meta({
            "x-requiredOneOf": [["ops"], ["replacements"]],
            dependentRequired: { slot: ["replacements"] },
          }),
      },
      async ({ container, ops, slot, replacements, tenant }) => {
        const graph = tenant ?? "notes";
        const exactlyOne = "send exactly one of ops or replacements";
        let edited: string[];
        try {
          let result: Record<string, unknown> & { noop: boolean };
          let text: string;
          if (replacements !== undefined) {
            if (ops !== undefined) return refuse("bad_args", exactlyOne);
            const patched = await patchContainer(
              facet,
              { container, slot, replacements },
              graph,
            );
            if (isPatchError(patched)) return refusalResult(patched);
            edited = patched.slots_changed;
            result = { ...patched };
            text = patched.noop
              ? "noop: the replacements changed nothing"
              : `patched ${String(patched.slots_changed.length)} block(s) in tx ${String(patched.tx)}`;
          } else if (ops !== undefined) {
            if (slot !== undefined) {
              return refuse("bad_args", "slot applies only to replacements");
            }
            const typed = containerOps(ops);
            if (typeof typed === "string") return refuse("bad_args", typed);
            const saved = await writeContainer(facet, container, typed, graph);
            edited = typed.flatMap((op) =>
              op.op === "update" ? [op.slot] : [],
            );
            result = { ...saved };
            text = saved.noop
              ? "noop: every op netted out"
              : `applied ${String(saved.applied.length)} op(s)`;
          } else {
            return refuse("bad_args", exactlyOne);
          }
          let tagOutcome = {};
          if (!result.noop && graph === "notes") {
            tagOutcome = await afterContainerWrite(facet, container);
            await publishNote(facet, container);
            if (edited.length > 0) {
              for (const other of await fanOutContainers(
                facet.dial,
                edited,
                container,
              )) {
                await afterContainerWrite(facet, other);
                await publishNote(facet, other);
              }
            }
          }
          return {
            content: [{ type: "text", text }],
            structuredContent: structured({ ...result, ...tagOutcome }),
          };
        } catch (err) {
          if (err instanceof SlotFactError) {
            return refuse("bad_args", err.message);
          }
          if (err instanceof PlacementError) {
            return placementRefusal(err);
          }
          if (err instanceof ChaosClientError) {
            return refusalResult({
              code: err.code,
              detail: err.message,
              violations: err.violations,
            });
          }
          throw err;
        }
      },
    );

    server.registerTool(
      "move_blocks",
      {
        outputSchema: outputSchemaOf("move_blocks"),
        annotations: {
          readOnlyHint: false,
          destructiveHint: true,
          idempotentHint: false,
        },
        title: "Move blocks between containers (one graph transaction)",
        description:
          "Move block slots from one container to another of the SAME " +
          "tenant in ONE graph transaction. The slots keep their token, " +
          "blob and facts; they land contiguous, in their original relative " +
          "order, at position (end by default, start, or after a slot " +
          "already in `to`). Every slot must be a member of `from` now, else " +
          "the whole batch refuses (not_found); a changed source, " +
          "destination or position refuses conflict. container_history " +
          "reaches a moved slot from both containers.",
        inputSchema: z.strictObject({
          from: z
            .string()
            .regex(NODE_TOKEN_RE)
            .describe("The source container's 64-hex token."),
          to: z
            .string()
            .regex(NODE_TOKEN_RE)
            .describe("The destination container's 64-hex token."),
          slots: z
            .array(
              z
                .string()
                .regex(NODE_TOKEN_RE)
                .describe("A member slot's 64-hex token."),
            )
            .min(1)
            .describe("The slot tokens to move (members of from)."),
          position: z
            .union([z.enum(["end", "start"]), z.string().regex(NODE_TOKEN_RE)])
            .meta({ type: "string" })
            .optional()
            .describe(
              'Default "end". "start", or a 64-hex slot token in `to` to ' +
                "land after.",
            ),
          tenant: z.enum(TENANTS).optional().describe("Default: notes."),
        }),
      },
      async ({ from, to, slots, position, tenant }) => {
        try {
          const moved = await moveBlocks(
            facet,
            {
              from,
              to,
              slots,
              ...(position !== undefined ? { position } : {}),
            },
            tenant ?? "notes",
          );
          return {
            content: [
              {
                type: "text",
                text: `moved ${String(moved.moved.length)} block(s)`,
              },
            ],
            structuredContent: structured({ ...moved }),
          };
        } catch (err) {
          if (err instanceof MoveBlocksError) {
            return refuse(err.code, err.message);
          }
          if (err instanceof ChaosClientError) {
            return refusalResult({
              code: err.code,
              detail: err.message,
              violations: err.violations,
            });
          }
          throw err;
        }
      },
    );
  }

  if (options?.containers !== undefined) {
    const facet = options.containers;
    server.registerTool(
      "read_container",
      {
        outputSchema: outputSchemaOf("read_container"),
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Read a container (ordered blocks, optionally as-of)",
        description:
          "042 F5 (Git for Ideas): resolve a container's tree and fetch its " +
          "prose in ONE batched blob lookup — blocks in position order. " +
          "as_of_tx reads the container as it stood at that transaction " +
          "(members since removed included). A tree fact naming an absent " +
          "blob surfaces as dangling (text null) — reported, never " +
          "fabricated. A placement block (one that references another " +
          "slot) carries ref {slot, container} and reads its origin's blobId " +
          "and text, as of the same transaction; an orphaned placement is " +
          "dangling with ref kept.",
        inputSchema: z.strictObject({
          container: containerRef(
            "The container node's 64-hex token, or its styx address " +
              "(able-frost-casual, bare or styx://). An address that names " +
              "no node refuses not_found.",
          ),
          as_of_tx: z
            .number()
            .int()
            .positive()
            .optional()
            .describe("Read the container as it stood at this transaction."),
          facts: z
            .boolean()
            .default(false)
            .describe(
              "Also answer each block's slot facts, each with its form " +
                "(node or literal).",
            ),
          placements: z
            .boolean()
            .default(false)
            .describe(
              "Also answer each block's placements: the slots (and their " +
                "containers) that reference it — the reverse index of ref.",
            ),
        }),
      },
      async ({ container, as_of_tx, facts, placements }) => {
        let token = container;
        if (isStyx(container)) {
          const hit = (await resolveStyx(facet.dial, [container])).tokens.get(
            container,
          );
          if (hit === undefined) return refuse("not_found", container);
          token = hit;
        }
        const result = await readContainer(facet, token, {
          ...(as_of_tx !== undefined ? { asOfTx: as_of_tx } : {}),
          facts,
          placements,
        });
        return {
          content: [
            {
              type: "text",
              text: `${String(result.blocks.length)} block(s)${
                as_of_tx !== undefined ? ` as of tx ${String(as_of_tx)}` : ""
              }`,
            },
          ],
          structuredContent: structured(result),
        };
      },
    );

    server.registerTool(
      "read_containers",
      {
        outputSchema: outputSchemaOf("read_containers"),
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "Read many containers at once (ordered blocks, batched)",
        description:
          "Batch read_container at HEAD: up to 500 containers in one tree " +
          "query and ONE blob lookup — never N calls. Each container answers " +
          "its revision (sha256 over the ordered slot:blobId pairs plus the " +
          "frontmatter), its frontmatter (or null) and its blocks in " +
          "position order, dangling surfaced exactly as read_container does. " +
          "texts=false skips the blob fetch and answers text null. An id " +
          "with no tree and no frontmatter is listed in missing. Fewer than " +
          "1 or more than 500 ids is refused as bad_args; a repeated id is " +
          "read once.",
        inputSchema: z.strictObject({
          containers: z
            .array(
              containerRef(
                "A container node's 64-hex token, or its styx address " +
                  "(bare or styx://).",
              ),
            )
            .min(1)
            .max(READ_CONTAINERS_MAX)
            .describe(
              "Container tokens or styx addresses (1 to 500). Each answer " +
                "echoes the ref as sent; an address naming no node is " +
                "listed in missing.",
            ),
          texts: z
            .boolean()
            .default(true)
            .describe("Fetch each block's prose; false answers text null."),
          facts: z
            .boolean()
            .default(false)
            .describe(
              "Also answer each block's slot facts, each with its form " +
                "(node or literal).",
            ),
        }),
      },
      async ({ containers, texts, facts }) => {
        if (containers.length < 1 || containers.length > READ_CONTAINERS_MAX) {
          return refusalResult({
            code: "bad_args",
            detail: `${String(containers.length)} containers; one call takes 1 to ${String(READ_CONTAINERS_MAX)}`,
          });
        }
        const asked = [...new Set(containers)];
        const { tokens, missing: unresolved } = await resolveStyx(
          facet.dial,
          asked.filter(isStyx),
        );
        const readable = asked.filter((c) => !unresolved.has(c));
        const tokenOf = (c: string): string => tokens.get(c) ?? c;
        const result =
          readable.length === 0
            ? { containers: [], missing: [] }
            : await readContainers(facet, [...new Set(readable.map(tokenOf))], {
                texts,
                facts,
              });
        if (tokens.size > 0 || unresolved.size > 0) {
          const rowOf = new Map(result.containers.map((r) => [r.container, r]));
          const gone = new Set(result.missing);
          result.containers = readable.flatMap((c) => {
            const row = rowOf.get(tokenOf(c));
            return row === undefined ? [] : [{ ...row, container: c }];
          });
          result.missing = asked.filter(
            (c) => unresolved.has(c) || gone.has(tokenOf(c)),
          );
        }
        return {
          content: [
            {
              type: "text",
              text: `${String(result.containers.length)} container(s), ${String(result.missing.length)} missing`,
            },
          ],
          structuredContent: structured(result),
        };
      },
    );

    server.registerTool(
      "container_history",
      {
        outputSchema: outputSchemaOf("container_history"),
        annotations: {
          readOnlyHint: true,
          destructiveHint: false,
          idempotentHint: true,
        },
        title: "A container's history (the graph's transactions)",
        description:
          "042 F5 (Git for Ideas): every transaction that touched the " +
          "container or any slot it EVER held (the door's log closure over " +
          "tree_member — removed members' edits stay reachable), ascending, " +
          "with authors and timestamps. No revision table: history IS the " +
          "graph. Reconstruct any moment with read_container(as_of_tx).",
        inputSchema: z.strictObject({
          container: z
            .string()
            .regex(NODE_TOKEN_RE)
            .describe("The container node's 64-hex token."),
        }),
      },
      async ({ container }) => {
        const transactions = await containerHistory(facet, container);
        return {
          content: [
            {
              type: "text",
              text: `${String(transactions.length)} transaction(s)`,
            },
          ],
          structuredContent: structured({
            transactions,
            count: transactions.length,
          }),
        };
      },
    );
  }

  if (options?.containers?.gc !== undefined) {
    const gc = options.containers.gc;
    const dial = options.containers.dial;
    server.registerTool(
      "blob_census",
      {
        outputSchema: outputSchemaOf("blob_census"),
        annotations: {
          readOnlyHint: false,
          destructiveHint: true,
          idempotentHint: false,
        },
        title: "The blob census (mark-and-sweep GC)",
        description:
          "F7 (Git for Ideas): the reachability census with the roles " +
          "swapped — the blob store asks, each tenant graph reports the " +
          "blob ids its LOG holds. A census with ANY reporter missing is " +
          "incomplete and reaps nothing. Mark-and-sweep: a complete census " +
          "marks the unheld; execute=true reaps only ids a PREVIOUS " +
          "complete census already marked and that are still unheld (the " +
          "grace window for saves in flight). Facts naming absent blobs " +
          "are reported dangling, never fixed. Held is the log, so only " +
          "never-referenced orphans ever reap.",
        inputSchema: z.strictObject({
          execute: z
            .boolean()
            .optional()
            .describe("Reap previously-marked, still-unheld blobs."),
        }),
      },
      async ({ execute }, extra) => {
        const report = await withHeartbeat(extra, "blob census", () =>
          runBlobCensus(
            { gc, dial },
            execute === true ? { execute: true } : {},
          ),
        );
        return {
          content: [
            {
              type: "text",
              text: report.complete
                ? `complete: ${String(report.held)} held, ${String(report.marked.length)} marked, ${String(report.reaped.length)} reaped, ${String(report.dangling.length)} dangling`
                : "INCOMPLETE census — nothing marked, nothing reaped",
            },
          ],
          structuredContent: structured(report),
        };
      },
    );
  }

  registerAglaiaVerbs(server, options?.telemetry);

  return server;
}
