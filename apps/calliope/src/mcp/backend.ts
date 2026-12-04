import { Client, Pool } from "pg";
import { dbLogin } from "@forge/stellar-core-ts";
import type { DbLogin, DbLoginOptions } from "@forge/stellar-core-ts";
import type { RevisionStore } from "../revision-store.js";
import {
  type ChaosFacet,
  FixtureChaosDial,
  LiveChaosDial,
  notesScope,
} from "../chaos-client.js";
import {
  BlobStore,
  FixtureBlobGc,
  FixtureBlobStore,
  PgBlobGc,
} from "../blob-store.js";
import type { ContainerFacet } from "../container-write.js";
import { FixtureTagStore, PgTagStore, type TagStore } from "../tag-store.js";
import { FixtureRevisionStore, PgRevisionStore } from "../revision-store.js";
import { attributing } from "../attributing-dial.js";

/** How the MCP reaches its store. */
export type BackendKind = "fixture" | "pg";

/** Read the configured backend kind: `fixture` only when asked for by
 *  CALLIOPE_MCP_BACKEND, otherwise the sovereign store (pg). */
export function backendKind(env: NodeJS.ProcessEnv = process.env): BackendKind {
  return env.CALLIOPE_MCP_BACKEND === "fixture" ? "fixture" : "pg";
}

/**
 * The sovereign store's connection string, or a loud refusal. `new Pool({})`
 * with an undefined connectionString silently falls back to libpq defaults —
 * a third wrong store — so absence throws here, at construction.
 */
function pgConnectionString(env: NodeJS.ProcessEnv): string {
  const url = env.DATABASE_URL;
  if (url === undefined || url === "") {
    throw new Error(
      "calliope: DATABASE_URL is required for the pg backend (the sovereign " +
        "store is the default since the F2 cutover). Set it, or select a " +
        "backend explicitly via CALLIOPE_MCP_BACKEND.",
    );
  }
  return url;
}

/**
 * The sovereign store's pool. With no `login` it is the bare DATABASE_URL,
 * exactly as before F7; with one (from {@link prepareBackend}) it is whatever
 * STELLAR_DB_AUTH asked for — in svid mode a stripped DSN and a pg Client
 * that presents the star's CURRENT SVID on every new connection
 * (stellar-core-ts dbauth).
 */
export function pgPool(
  env: NodeJS.ProcessEnv,
  login?: DbLogin<typeof Client>,
): Pool {
  return new Pool(login ?? { connectionString: pgConnectionString(env) });
}

/** The full backend a server runs against: the facet stores. */
export interface Backend {
  /** The revision store (C4). */
  revisions?: RevisionStore;
  /** The graph-write muscle (C8). */
  chaos?: ChaosFacet;
  /** The container surface (041 F4) — the blob store + the dial, the
   *  write path's facet. */
  containers?: ContainerFacet;
  /** The tag mirror (C9). */
  tags?: TagStore;
}

/** Build the facet stores from one backend selection. */
export function makeBackend(
  kind: BackendKind = backendKind(),
  env: NodeJS.ProcessEnv = process.env,
  login?: DbLogin<typeof Client>,
): Backend {
  const scope = notesScope(env);
  if (kind === "fixture") {
    const revisions = new FixtureRevisionStore();
    const dial = attributing(new FixtureChaosDial(), revisions);
    const blobs = new FixtureBlobStore();
    return {
      revisions,
      chaos: { dial, scope },
      containers: { blobs, dial, gc: new FixtureBlobGc(blobs) },
      tags: new FixtureTagStore(),
    };
  }
  const pool = pgPool(env, login);
  const revisions = new PgRevisionStore(pool);
  const dial = attributing(new LiveChaosDial(), revisions);
  return {
    revisions,
    chaos: { dial, scope },
    containers: { blobs: new BlobStore(pool), dial, gc: new PgBlobGc(pool) },
    tags: new PgTagStore(pool),
  };
}

/**
 * {@link makeBackend} with the database login resolved first — what a running
 * star calls. The pg backend's login comes from STELLAR_DB_AUTH
 * (stellar-core-ts `dbLogin`): unset or "kairos" is the DSN as delivered;
 * "svid" waits (bounded) for the workload identity, so a fresh pod that beats
 * SPIRE to its first connect pauses instead of crashing. `opts` is the
 * test seam (the identity source, the wait).
 */
export async function prepareBackend(
  kind: BackendKind = backendKind(),
  env: NodeJS.ProcessEnv = process.env,
  opts: DbLoginOptions = {},
): Promise<Backend> {
  if (kind !== "pg") return makeBackend(kind, env);
  const login = await dbLogin(pgConnectionString(env), Client, {
    ...opts,
    env,
  });
  return makeBackend(kind, env, login);
}

/** Async init for a {@link Backend}: bootstrap every pg-backed schema. */
export async function initBackend(backend: Backend): Promise<void> {
  if (backend.containers?.blobs instanceof BlobStore) {
    await backend.containers.blobs.ensureSchema();
  }
  if (backend.revisions instanceof PgRevisionStore) {
    await backend.revisions.ensureSchema();
  }
  if (backend.tags instanceof PgTagStore) {
    await backend.tags.ensureSchema();
  }
}
