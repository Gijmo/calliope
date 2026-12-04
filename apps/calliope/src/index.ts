/**
 * @forge/calliope — the Notes & Prose Muse's wire. The body service behind
 * `calliope-mcp`: the container body model and its stores.
 */
export type { Section, SectionInput, BodyClient } from "./types.js";
export { between, compareKeys, sequence } from "./order-key.js";

export {
  PgDocumentStore,
  FixtureDocumentStore,
  sha256 as documentSha256,
} from "./document-store.js";
export type {
  DocumentStore,
  DocumentRow,
  WriteDocumentInput,
  WriteDocumentResult,
  ListDocumentsQuery,
} from "./document-store.js";

export { PgRevisionStore, FixtureRevisionStore } from "./revision-store.js";
export type {
  RevisionStore,
  RevisionRow,
  RevisionDeltaRow,
  RevisionQuery,
} from "./revision-store.js";
