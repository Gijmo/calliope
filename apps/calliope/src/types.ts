/** The public seam between a render surface (e.g. Tantalus) and Calliope. */
export interface Section {
  /**
   * The section node's placement id. This is a *placement* identity, not a
   * content hash — content-addressing of the prose itself is the substrate's
   * job on the `text` literal. Two sections with identical prose are still two
   * distinct ids.
   */
  id: string;
  /** The section's prose. */
  text: string;
  /** The fractional sort key. Sections render in ascending `order_key`,
   *  compared as raw bytes (COLLATE "C"), never numerically. */
  orderKey: string;
}

/**
 * An incoming section on a coarse save. Position is conveyed by *array order* —
 * the caller hands Calliope the sections in display order and Calliope mints the
 * fractional `order_key` literals. No id and no order key are supplied: a save
 * reconciles the whole body, so the store owns identity + ordering.
 */
export interface SectionInput {
  /** The section's prose. */
  text: string;
}

/**
 * One block-grain write op (A11) — the editor's diff carried as-is through
 * the wire, the store write, the block-op log, and the revision surface.
 */
export type SectionOp =
  | { op: "add"; text: string; orderKey: string }
  | { op: "update"; sectionId: string; text: string; orderKey?: string }
  | { op: "delete"; sectionId: string }
  | { op: "reorder"; sectionId: string; orderKey: string };

/** Per-op result, aligned to the ops array: the section's post-apply
 *  placement id + order key (for `delete`, the removed id + last key). */
export interface AppliedOp {
  id: string;
  orderKey: string;
}

/** The {@link BodyClient.applySectionOps} result: the full post-apply body
 *  (sorted) + the per-op alignment. */
export interface ApplySectionOpsResult {
  sections: Section[];
  applied: AppliedOp[];
}

/** The desktop body transport: what the local engine store implements and the
 *  sidecar's path-addressed verbs call. */
export interface BodyClient {
  /** Resolve a node's body, sorted by `orderKey` (COLLATE "C"); a node with
   *  no body resolves to `[]`. */
  readBody(nodeId: string): Promise<Section[]>;

  /** Coarse-save: reconcile the node's body to `sections` (in display order). */
  saveBody(nodeId: string, sections: SectionInput[]): Promise<void>;

  /** Single-section copy-on-write edit: replace the prose of `sectionId`
   *  under `nodeId`, leaving every other section and the order untouched. */
  editSection(
    nodeId: string,
    sectionId: string,
    text: string,
  ): Promise<Section>;

  /** Block-grain transactional write: apply the {@link SectionOp} batch, all
   *  ops or none. An op whose `sectionId` is not a current section rejects
   *  the whole batch with a `stale_section` error. */
  applySectionOps(
    nodeId: string,
    ops: SectionOp[],
  ): Promise<ApplySectionOpsResult>;

  /** The body's stored write-events, newest first. */
  readRevisions(nodeId: string, limit?: number): Promise<RevisionMeta[]>;

  /** Bulk prose-presence: active-block counts for every id in `nodeIds` that
   *  has a body; ids with none are absent from the map. */
  hasBody(nodeIds: readonly string[]): Promise<Map<string, number>>;

  /** Reconstruct the body as it stood at the write-event `revision`; a
   *  revision predating the body resolves to `[]`. */
  readRevisionAt(nodeId: string, revision: string): Promise<Section[]>;
}

/** One write-event in a body's copy-on-write lineage (the A8 history surface). */
export interface RevisionMeta {
  revision: string;
  kind: "save" | "edit" | "ops";
  authoredBy: string;
  kafkaOffset: number | null;
  sections: number;
}

/**
 * 028 ("Look At This" F5, mirroring theia 058/F3): the focus-pointer
 * payload — discriminated from day one so a shell-level register is a
 * widening, not a rewrite. This is a byte-compatible MIRROR of theia's
 * `packages/aglaia/src/types.ts` BodyPointer; both sides pin the shape with
 * tests, so a divergence goes red on whichever side moved.
 */
export interface BodyPointer {
  kind: "body";
  /** The note/node the pointer addresses (the backend's node id). */
  node: string;
  /** The stable section (block) placement id inside the node's body. */
  section: string;
  /** UTF-16 code-unit offset range into the section's plain text. */
  offsetFrom: number;
  offsetTo: number;
  /** The excerpt as resolved AT CAPTURE — the drift witness. */
  text: string;
  /** ISO-8601 UTC capture moment. */
  ts: string;
}

/** The focus-pointer union — one variant today; widened by adding kinds. */
export type FocusPointer = BodyPointer;

/** Narrow an unknown payload to a {@link BodyPointer}. Unknown kinds and
 *  malformed shapes answer false — tolerated, never thrown. */
export function isBodyPointer(p: unknown): p is BodyPointer {
  if (p === null || typeof p !== "object") return false;
  const c = p as Record<string, unknown>;
  return (
    c.kind === "body" &&
    typeof c.node === "string" &&
    typeof c.section === "string" &&
    typeof c.offsetFrom === "number" &&
    typeof c.offsetTo === "number" &&
    typeof c.text === "string" &&
    typeof c.ts === "string"
  );
}

/**
 * The note-grain body surface: what a container-backed adapter
 * (`containerBodies`, calliope#5290) and a full {@link BodyClient} both
 * satisfy. The note verbs and the inline-tag reconcile take THIS, so a
 * backend whose body client still dials a retired table cannot be handed to
 * them by type.
 */
export type NoteBodies = Pick<BodyClient, "readBody" | "saveBody">;

/** A graph node token: 64 lowercase hex. The one pattern the verbs' schemas
 *  advertise and their handlers check. */
export const NODE_TOKEN_RE = /^[0-9a-f]{64}$/;
