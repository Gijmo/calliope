import { execSync } from "node:child_process";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { Pool } from "pg";
import { BlobStore } from "../src/blob-store.js";

function dockerAvailable(): boolean {
  try {
    execSync("docker info", { stdio: "ignore", timeout: 15_000 });
    return true;
  } catch {
    return false;
  }
}

const HAVE_DOCKER = dockerAvailable();

describe.skipIf(!HAVE_DOCKER)("BlobStore (real postgres)", () => {
  let containerId = "";
  let pool: Pool;
  let store: BlobStore;

  async function rowCount(): Promise<number> {
    const res = await pool.query<{ n: number }>(
      `SELECT count(*)::int AS n FROM blobs`,
    );
    return res.rows[0]?.n ?? 0;
  }

  beforeAll(async () => {
    containerId = execSync(
      "docker run -d --rm -e POSTGRES_PASSWORD=test -e POSTGRES_DB=calliope" +
        " -p 127.0.0.1:0:5432 postgres:17-alpine",
      { encoding: "utf8" },
    ).trim();
    const portLine = execSync(`docker port ${containerId} 5432/tcp`, {
      encoding: "utf8",
    }).trim();
    const port = Number(portLine.split(":").pop());

    pool = new Pool({
      host: "127.0.0.1",
      port,
      user: "postgres",
      password: "test",
      database: "calliope",
    });
    for (let i = 0; ; i++) {
      try {
        await pool.query("SELECT 1");
        break;
      } catch (err) {
        if (i > 60) throw err;
        await new Promise((r) => setTimeout(r, 500));
      }
    }
    store = new BlobStore(pool);
    await store.ensureSchema();
    await store.ensureSchema();
  }, 120_000);

  afterAll(async () => {
    await pool.end();
    if (containerId)
      execSync(`docker rm -f ${containerId}`, { stdio: "ignore" });
  });

  it("has exactly {id, text} as columns — no structural attribute", async () => {
    const res = await pool.query<{ column_name: string }>(
      `SELECT column_name FROM information_schema.columns
        WHERE table_name = 'blobs' ORDER BY column_name`,
    );
    expect(res.rows.map((r) => r.column_name)).toEqual(["id", "text"]);
  });

  it("mints once, dedupes forever (row count asserted)", async () => {
    const text = "The quick brown fox jumps over the lazy dog.";
    const first = await store.mint(text);
    const before = await rowCount();
    const second = await store.mint(text);
    const third = await store.mint(text);
    expect(second).toBe(first);
    expect(third).toBe(first);
    expect(await rowCount()).toBe(before);
  });

  it("gives distinct content distinct ids", async () => {
    const a = await store.mint("alpha paragraph");
    const b = await store.mint("beta paragraph");
    expect(a).not.toBe(b);
  });

  it("treats NFC and NFD forms as distinct blobs (byte identity)", async () => {
    const nfc = "caf\u00e9 identity test";
    const nfd = "cafe\u0301 identity test";
    const a = await store.mint(nfc);
    const b = await store.mint(nfd);
    expect(a).not.toBe(b);
    expect(await store.getText(a)).toBe(nfc);
    expect(await store.getText(b)).toBe(nfd);
  });

  it("round-trips the empty blob", async () => {
    const id = await store.mint("");
    expect(await store.getText(id)).toBe("");
    expect(await store.mint("")).toBe(id);
  });

  it("dedupes multi-kilobyte prose (past the ~2.7KB btree row ceiling)", async () => {
    const big = "A long paragraph of durable prose. ".repeat(300);
    const first = await store.mint(big);
    const before = await rowCount();
    const second = await store.mint(big);
    expect(second).toBe(first);
    expect(await rowCount()).toBe(before);
    expect(await store.getText(first)).toBe(big);
  });

  it("returns null for an id that names nothing", async () => {
    expect(await store.getText("999999999")).toBeNull();
  });

  it("returns null for content never stored", async () => {
    expect(await store.findByContent("never minted, never seen")).toBeNull();
  });

  it("finds stored content by bytes", async () => {
    const text = "content-probe target paragraph";
    const id = await store.mint(text);
    expect(await store.findByContent(text)).toBe(id);
  });

  it("answers full-text queries ranked, [] on no match", async () => {
    const hitA = await store.mint("The zeppelin drifted over the harbor.");
    const hitB = await store.mint(
      "A zeppelin, another zeppelin, and a third zeppelin in formation.",
    );
    const miss = await store.mint("Nothing airborne in this sentence.");
    const hits = await store.search("zeppelin");
    const ids = hits.map((h) => h.id);
    expect(ids).toContain(hitA);
    expect(ids).toContain(hitB);
    expect(ids).not.toContain(miss);
    expect(ids.indexOf(hitB)).toBeLessThan(ids.indexOf(hitA));
    expect(await store.search("xylophonequark")).toEqual([]);
  });

  it("converges 32 concurrent mints of one text onto one row", async () => {
    const text = "concurrently minted paragraph, exactly one home";
    const before = await rowCount();
    const ids = await Promise.all(
      Array.from({ length: 32 }, () => store.mint(text)),
    );
    expect(new Set(ids).size).toBe(1);
    expect(await rowCount()).toBe(before + 1);
  });

  it("fetches a 50-block container's prose in one batched read (measured)", async () => {
    const ids: string[] = [];
    for (let i = 0; i < 50; i++) {
      ids.push(
        await store.mint(
          `Measurement block ${String(i)}: ` + "durable prose. ".repeat(64),
        ),
      );
    }
    const runs: number[] = [];
    for (let r = 0; r < 5; r++) {
      const t0 = performance.now();
      const texts = await store.getTexts(ids);
      runs.push(performance.now() - t0);
      expect(texts.size).toBe(50);
    }
    const mean = runs.reduce((a, b) => a + b, 0) / runs.length;

    console.log(
      `[measurement 042 SC-004] batched getTexts(50 x ~1KB): mean ${mean.toFixed(2)}ms over ${String(runs.length)} runs (${runs.map((r) => r.toFixed(1)).join(", ")})`,
    );
    expect(mean).toBeLessThan(250);
  });

  it("exposes no mutating surface beyond mint", () => {
    const surface = Object.getOwnPropertyNames(BlobStore.prototype).sort();
    expect(surface).toEqual([
      "constructor",
      "findByContent",
      "getText",
      "getTexts",
      "mint",
      "search",
    ]);
  });
});
