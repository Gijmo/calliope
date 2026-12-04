import type { Pool } from "pg";

/** ts_rank score — an ordering signal only; the absolute value is meaningless. */
export interface BlobSearchHit {
  /** blobs.id as a decimal string — bigint never crosses through number. */
  id: string;
  rank: number;
}

const CONTENT_KEY = `blob_content_hash(text)`;

const SCHEMA_SQL = `
-- 039 blobs: content-deduped immutable prose — the blob store the tree
-- (chaos facts) will name. Identity and text ONLY: membership, ordering,
-- currency, lineage and authorship are graph concerns, never columns here.
-- Content addressing is a unique EXPRESSION index (no hash column): a raw
-- btree UNIQUE on text caps out at ~2.7 KB per index row, and sha256(bytea)
-- is builtin from PG 11. convert_to() is only STABLE (server-encoding
-- dependent), so the hash is wrapped in a declared-IMMUTABLE function: honest
-- on any UTF-8 database, and this deployment is UTF-8 — a non-UTF-8 server
-- would fail loudly at conversion, never silently mis-dedupe.
CREATE OR REPLACE FUNCTION blob_content_hash(t text) RETURNS bytea
  LANGUAGE sql IMMUTABLE PARALLEL SAFE RETURNS NULL ON NULL INPUT
  RETURN sha256(convert_to(t, 'UTF8'));
CREATE TABLE IF NOT EXISTS blobs (
  id   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  text text   NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS blobs_content_key
  ON blobs (blob_content_hash(text));
CREATE INDEX IF NOT EXISTS blobs_text_fts
  ON blobs USING gin (to_tsvector('english', text));
-- 044 blob GC (F7): the census's mark-and-sweep state. A blob id lands
-- here when a COMPLETE census found it unheld; it is reaped only when a
-- LATER complete census still finds it unheld — the grace window that
-- protects blobs minted for a save still in flight. GC state, not blob
-- structure: the blobs table itself stays two columns.
CREATE TABLE IF NOT EXISTS blob_gc_marks (
  id        bigint PRIMARY KEY,
  marked_at timestamptz NOT NULL DEFAULT now()
);
`;

/** The prose-store surface the write path consumes — implemented by the
 *  real {@link BlobStore} and, for the fixture backend, by
 *  {@link FixtureBlobStore} (one model, two engines — the fixture cannot
 *  drift from the store the fleet runs). */
export interface ProseStore {
  mint(text: string): Promise<string>;
  getText(id: string): Promise<string | null>;
  /** Batched fetch — ONE round trip whatever the count; ids that resolve
   *  to nothing are simply missing from the map (the caller marks them
   *  dangling). Empty input answers an empty map with no query. */
  getTexts(ids: string[]): Promise<Map<string, string>>;
  findByContent(text: string): Promise<string | null>;
  search(query: string, limit?: number): Promise<BlobSearchHit[]>;
}

export class BlobStore implements ProseStore {
  readonly #pool: Pool;

  constructor(pool: Pool) {
    this.#pool = pool;
  }

  /** Bootstrap the blob tables and GC marks (idempotent). */
  async ensureSchema(): Promise<void> {
    await this.#pool.query(SCHEMA_SQL);
  }

  /**
   * Idempotent content-addressed mint. New text inserts and returns the new
   * id; byte-identical text writes NOTHING and returns the existing id.
   * Race-safe: concurrent duplicate mints converge on one row via
   * ON CONFLICT DO NOTHING (the loser's select sees the winner's commit).
   * The fallback select re-checks text equality so a hash collision would
   * fail loudly (no row returned) instead of unifying distinct prose.
   */
  async mint(text: string): Promise<string> {
    const inserted = await this.#pool.query<{ id: string }>(
      `INSERT INTO blobs (text) VALUES ($1)
       ON CONFLICT (${CONTENT_KEY}) DO NOTHING
       RETURNING id`,
      [text],
    );
    const insertedRow = inserted.rows[0];
    if (insertedRow) return insertedRow.id;
    const existing = await this.findByContent(text);
    if (existing === null)
      throw new Error(
        "blob mint failed: content-key conflict but no row matches the text",
      );
    return existing;
  }

  /** Exact stored text for an id; null when the id names nothing. */
  async getText(id: string): Promise<string | null> {
    const res = await this.#pool.query<{ text: string }>(
      `SELECT text FROM blobs WHERE id = $1`,
      [id],
    );
    return res.rows[0]?.text ?? null;
  }

  async getTexts(ids: string[]): Promise<Map<string, string>> {
    const out = new Map<string, string>();
    if (ids.length === 0) return out;
    const res = await this.#pool.query<{ id: string; text: string }>(
      `SELECT id, text FROM blobs WHERE id = ANY($1::bigint[])`,
      [ids],
    );
    for (const row of res.rows) out.set(row.id, row.text);
    return out;
  }

  /** The id for byte-identical stored text; null when never stored. */
  async findByContent(text: string): Promise<string | null> {
    const res = await this.#pool.query<{ id: string }>(
      `SELECT id FROM blobs
        WHERE ${CONTENT_KEY} = blob_content_hash($1)
          AND text = $1`,
      [text],
    );
    return res.rows[0]?.id ?? null;
  }

  /**
   * Ranked full-text search (GIN-backed). Empty result for a no-match or
   * stopword-only query — never an error.
   */
  async search(query: string, limit = 20): Promise<BlobSearchHit[]> {
    const res = await this.#pool.query<{ id: string; rank: number }>(
      `SELECT id,
              ts_rank(to_tsvector('english', text),
                      websearch_to_tsquery('english', $1))::float8 AS rank
         FROM blobs
        WHERE to_tsvector('english', text)
              @@ websearch_to_tsquery('english', $1)
        ORDER BY rank DESC, id
        LIMIT $2`,
      [query, limit],
    );
    return res.rows.map((r) => ({ id: r.id, rank: r.rank }));
  }
}

/** In-memory ProseStore for the fixture backend and the tool tests:
 *  byte-identical dedup, decimal ids, no ranking (search answers matches
 *  unranked — the write path never searches; the real ranking contract is
 *  the pg suite's). */
export class FixtureBlobStore implements ProseStore {
  readonly #byText = new Map<string, string>();
  readonly #byId = new Map<string, string>();
  #seq = 0;

  mint(text: string): Promise<string> {
    const hit = this.#byText.get(text);
    if (hit !== undefined) return Promise.resolve(hit);
    this.#seq += 1;
    const id = String(this.#seq);
    this.#byText.set(text, id);
    this.#byId.set(id, text);
    return Promise.resolve(id);
  }

  getText(id: string): Promise<string | null> {
    return Promise.resolve(this.#byId.get(id) ?? null);
  }

  getTexts(ids: string[]): Promise<Map<string, string>> {
    const out = new Map<string, string>();
    for (const id of ids) {
      const text = this.#byId.get(id);
      if (text !== undefined) out.set(id, text);
    }
    return Promise.resolve(out);
  }

  findByContent(text: string): Promise<string | null> {
    return Promise.resolve(this.#byText.get(text) ?? null);
  }

  search(query: string): Promise<BlobSearchHit[]> {
    const out: BlobSearchHit[] = [];
    for (const [id, text] of this.#byId) {
      if (query !== "" && text.includes(query)) out.push({ id, rank: 0 });
    }
    return Promise.resolve(out);
  }

  /** Test helper: how many blobs exist (dedup assertions). */
  get size(): number {
    return this.#byId.size;
  }

  /** Every id, ascending (the census's candidate universe). */
  allIds(): string[] {
    return [...this.#byId.keys()].sort((a, b) => Number(a) - Number(b));
  }

  /** The census's reap (F7) — the one sanctioned deletion. */
  reapIds(ids: string[]): number {
    let n = 0;
    for (const id of ids) {
      const text = this.#byId.get(id);
      if (text === undefined) continue;
      this.#byId.delete(id);
      this.#byText.delete(text);
      n += 1;
    }
    return n;
  }
}

/** The census's store-side surface (F7) — deliberately NOT on ProseStore:
 *  reaping is the census's one sanctioned mutation, and the general prose
 *  surface stays read-and-mint only (the F1 pin holds). */
export interface GcStore {
  /** Highest minted id at snapshot time; null on an empty store. */
  maxId(): Promise<string | null>;
  /** Every id ≤ upTo (the census's candidate universe). */
  listIdsUpTo(upTo: string): Promise<string[]>;
  /** Ids marked unheld by a previous complete census. */
  readMarks(): Promise<string[]>;
  /** Replace the mark set (only ever called after a COMPLETE census). */
  writeMarks(ids: string[]): Promise<void>;
  /** Delete reaped blobs + their marks. Returns the count removed. */
  reap(ids: string[]): Promise<number>;
}

/** GcStore over the sovereign store — same pool, separate class. */
export class PgBlobGc implements GcStore {
  readonly #pool: Pool;
  constructor(pool: Pool) {
    this.#pool = pool;
  }
  async maxId(): Promise<string | null> {
    const res = await this.#pool.query<{ max: string | null }>(
      `SELECT max(id)::text AS max FROM blobs`,
    );
    return res.rows[0]?.max ?? null;
  }
  async listIdsUpTo(upTo: string): Promise<string[]> {
    const res = await this.#pool.query<{ id: string }>(
      `SELECT id FROM blobs WHERE id <= $1 ORDER BY id`,
      [upTo],
    );
    return res.rows.map((r) => r.id);
  }
  async readMarks(): Promise<string[]> {
    const res = await this.#pool.query<{ id: string }>(
      `SELECT id FROM blob_gc_marks ORDER BY id`,
    );
    return res.rows.map((r) => r.id);
  }
  async writeMarks(ids: string[]): Promise<void> {
    await this.#pool.query(`DELETE FROM blob_gc_marks`);
    if (ids.length === 0) return;
    await this.#pool.query(
      `INSERT INTO blob_gc_marks (id)
       SELECT unnest($1::bigint[]) ON CONFLICT (id) DO NOTHING`,
      [ids],
    );
  }
  async reap(ids: string[]): Promise<number> {
    if (ids.length === 0) return 0;
    const res = await this.#pool.query(
      `DELETE FROM blobs WHERE id = ANY($1::bigint[])`,
      [ids],
    );
    await this.#pool.query(
      `DELETE FROM blob_gc_marks WHERE id = ANY($1::bigint[])`,
      [ids],
    );
    return res.rowCount ?? 0;
  }
}

/** GcStore over the in-memory fixture — one model, two engines. */
export class FixtureBlobGc implements GcStore {
  #marks: string[] = [];
  constructor(private readonly store: FixtureBlobStore) {}
  maxId(): Promise<string | null> {
    const ids = this.store.allIds();
    return Promise.resolve(
      ids.length === 0 ? null : (ids[ids.length - 1] ?? null),
    );
  }
  listIdsUpTo(upTo: string): Promise<string[]> {
    return Promise.resolve(
      this.store.allIds().filter((id) => Number(id) <= Number(upTo)),
    );
  }
  readMarks(): Promise<string[]> {
    return Promise.resolve([...this.#marks]);
  }
  writeMarks(ids: string[]): Promise<void> {
    this.#marks = [...ids];
    return Promise.resolve();
  }
  reap(ids: string[]): Promise<number> {
    const n = this.store.reapIds(ids);
    this.#marks = this.#marks.filter((id) => !ids.includes(id));
    return Promise.resolve(n);
  }
}
