import { AsyncLocalStorage } from "node:async_hooks";

/** Clock skew tolerated at either edge of a spent jti's lifetime. */
export const LEEWAY_S = 5;

/**
 * The REST paths an assertion may ride: the six body-write verbs, plus
 * delete_note's live face. The adapter spells dry_run:false as the `/live` path
 * suffix (stellar-core rest/table.ts DANGEROUS); calliope's other verbs have no
 * dry_run, force or confirm, so they have no suffixed path.
 */
export const WRITE_VERB_PATHS: ReadonlySet<string> = new Set([
  "/v1/write_container",
  "/v1/create_note",
  "/v1/set_properties",
  "/v1/delete_note",
  "/v1/delete_note/live",
  "/v1/restore_note",
  "/v1/move_blocks",
]);

/** Why an assertion was not honoured: the HTTP status and a stable code. */
export class ActRefusal extends Error {
  override readonly name = "ActRefusal";
  constructor(
    readonly status: 401 | 403 | 413 | 503,
    readonly code:
      | "act_assertion_invalid"
      | "act_assertion_forbidden"
      | "act_assertion_replayed"
      | "act_assertion_unavailable",
    detail: string,
  ) {
    super(detail);
  }
}

/** What the gate needs: the SPIFFE trust domain a caller's identity lives in. */
export interface ActConfig {
  readonly trustDomain: string;
}

/** The trust domain Kairos issues identities in; env overrides. */
export const DEFAULT_TRUST_DOMAIN = "notusmi.com";

/** The config from the environment: `CALLIOPE_ACT_TRUST_DOMAIN`, else the default. */
export function actConfigFromEnv(
  env: NodeJS.ProcessEnv = process.env,
): ActConfig {
  const trustDomain = (env.CALLIOPE_ACT_TRUST_DOMAIN ?? "").trim();
  return { trustDomain: trustDomain || DEFAULT_TRUST_DOMAIN };
}

/** Spends a jti once. `true` = this call spent it; `false` = already spent. */
export interface JtiStore {
  claimJti(jti: string, expUnix: number): Promise<boolean>;
}

/** In-memory {@link JtiStore} (tests, fixture backend). Entries live until exp. */
export class MemoryJtiStore implements JtiStore {
  readonly #seen = new Map<string, number>();

  claimJti(jti: string, expUnix: number): Promise<boolean> {
    const nowS = Math.floor(Date.now() / 1000);
    for (const [k, exp] of this.#seen) {
      if (exp + LEEWAY_S < nowS) this.#seen.delete(k);
    }
    if (this.#seen.has(jti)) return Promise.resolve(false);
    this.#seen.set(jti, expUnix);
    return Promise.resolve(true);
  }
}

/** A verified assertion, as the write path sees it. */
export interface ActAuthor {
  /** `human/<handle>`: the full form, as recorded. */
  readonly authoredBy: string;
  /**
   * The verified human's SPIFFE id, `spiffe://<td>/human/<handle>`: what a
   * chaos capture made for this request records as `on_behalf_of`.
   */
  readonly subject: string;
  /** `star/charon`. */
  readonly via: string;
  readonly jti: string;
  /** The REST path's verb, e.g. `write_container`. */
  readonly verb: string;
}

const authors = new AsyncLocalStorage<ActAuthor>();

/** Run `fn` with a verified author on its async context. Only the gate calls this. */
export function withActAuthor<T>(author: ActAuthor, fn: () => T): T {
  return authors.run(author, fn);
}

/** The verified author of the current request, or undefined (unattributed). */
export function actAuthor(): ActAuthor | undefined {
  return authors.getStore();
}

/**
 * A waypoint-verified caller that is not a human (a session, a star): no
 * authorship row, but chaos still records who the write was for.
 */
const callerSubjects = new AsyncLocalStorage<string>();

/** Run `fn` with a verified non-human caller on its async context. Only the gate calls this. */
export function withCallerSubject<T>(subject: string, fn: () => T): T {
  return callerSubjects.run(subject, fn);
}

/**
 * Who a chaos write made now is for: the verified human author's SPIFFE id,
 * else the verified caller's, else "" (unattributed: nothing rides).
 */
export function onBehalfOf(): string {
  return authors.getStore()?.subject ?? callerSubjects.getStore() ?? "";
}

export const HANDLE_RE = /^[a-z0-9][a-z0-9._-]{0,62}$/;
