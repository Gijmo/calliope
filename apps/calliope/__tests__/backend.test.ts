import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Client, type Pool } from "pg";
import { afterAll, describe, expect, it } from "vitest";
import {
  type Backend,
  backendKind,
  initBackend,
  makeBackend,
  pgPool,
  prepareBackend,
} from "../src/mcp/backend.js";
import { BlobStore } from "../src/blob-store.js";
import { FixtureChaosDial } from "../src/chaos-client.js";

describe("backendKind — backend selection from env", () => {
  it("returns 'fixture' when CALLIOPE_MCP_BACKEND=fixture", () => {
    expect(backendKind({ CALLIOPE_MCP_BACKEND: "fixture" })).toBe("fixture");
  });

  it("defaults to 'pg' when no relevant env vars are set", () => {
    expect(backendKind({})).toBe("pg");
  });

  it("selects 'pg' when DATABASE_URL is set", () => {
    expect(backendKind({ DATABASE_URL: "postgresql://x/y" })).toBe("pg");
  });

  it("CALLIOPE_MCP_BACKEND=pg selects 'pg'", () => {
    expect(backendKind({ CALLIOPE_MCP_BACKEND: "pg" })).toBe("pg");
  });
});

describe("pg fail-fast — a missing DATABASE_URL refuses the boot (F2)", () => {
  it("makeBackend('pg') throws naming DATABASE_URL when it is absent", () => {
    expect(() => makeBackend("pg", {})).toThrow(/DATABASE_URL/);
  });

  it("makeBackend('pg') throws when DATABASE_URL is empty", () => {
    expect(() => makeBackend("pg", { DATABASE_URL: "" })).toThrow(
      /DATABASE_URL/,
    );
  });
});

describe("initBackend", () => {
  it("bootstraps the blobs schema on the pg blob store, and no legacy tables", async () => {
    const queries: string[] = [];
    const fakePool = {
      query: (sql: string) => {
        queries.push(sql);
        return Promise.resolve({ rows: [] });
      },
    } as unknown as ConstructorParameters<typeof BlobStore>[0];
    await initBackend({
      containers: {
        blobs: new BlobStore(fakePool),
        dial: new FixtureChaosDial(),
      },
    });
    expect(
      queries.some((q) => q.includes("CREATE TABLE IF NOT EXISTS blobs")),
    ).toBe(true);
    expect(
      queries.some((q) => q.includes("CREATE TABLE IF NOT EXISTS sections")),
    ).toBe(false);
  });
});

describe("F7 — the pg login follows STELLAR_DB_AUTH", () => {
  const root = mkdtempSync(join(tmpdir(), "calliope-dbauth-"));
  const caFile = join(root, "ca.crt");
  writeFileSync(caFile, "THE-CA");
  afterAll(() => {
    rmSync(root, { recursive: true, force: true });
  });
  const svidUrl = `postgresql://calliope_svid@aether:5432/calliope?sslmode=verify-full&sslrootcert=${caFile}`;
  const identity = {
    current: () => ({ certPem: "SVID-CERT", keyPem: "SVID-KEY" }),
  };
  const poolOf = (backend: Backend): Pool =>
    (backend.tags as unknown as { pool: Pool }).pool;

  it("pgPool without a login is the bare DATABASE_URL", () => {
    const pool = pgPool({ DATABASE_URL: "postgresql://u:pw@aether/calliope" });
    expect(pool.options.connectionString).toBe(
      "postgresql://u:pw@aether/calliope",
    );
    expect(pool.options.Client).toBeUndefined();
  });

  it("pgPool without a login refuses a missing DATABASE_URL", () => {
    expect(() => pgPool({})).toThrow(/DATABASE_URL/);
  });

  it("kairos (unset): the pool dials the delivered DSN, no identity asked for", async () => {
    let opened = 0;
    const backend = await prepareBackend(
      "pg",
      { DATABASE_URL: "postgresql://v-calliope-1:pw@aether/calliope" },
      {
        source: () => {
          opened++;
          return Promise.resolve(identity);
        },
      },
    );
    const pool = poolOf(backend);
    expect(pool.options.connectionString).toBe(
      "postgresql://v-calliope-1:pw@aether/calliope",
    );
    expect(pool.options.Client).toBeUndefined();
    expect(opened).toBe(0);
  });

  it("svid: every facet's pool presents the live SVID, verify-full against the CA", async () => {
    const backend = await prepareBackend(
      "pg",
      { DATABASE_URL: svidUrl, STELLAR_DB_AUTH: "svid" },
      { source: () => Promise.resolve(identity), pollMs: 5 },
    );
    const pool = poolOf(backend);
    expect(pool.options.connectionString).toBe(
      "postgresql://calliope_svid@aether:5432/calliope",
    );
    const PoolClient = pool.options.Client;
    expect(PoolClient).toBeDefined();
    const client = new (PoolClient ?? Client)(pool.options);
    expect(client).toBeInstanceOf(Client);
    const ssl = (
      client as unknown as {
        connectionParameters: { ssl: Record<string, unknown> };
      }
    ).connectionParameters.ssl;
    expect(ssl).toEqual({
      ca: "THE-CA",
      cert: "SVID-CERT",
      rejectUnauthorized: true,
    });
    expect(ssl.key).toBe("SVID-KEY");
  });

  it("svid: the env the backend reads is the env the mode is read from", async () => {
    await expect(
      prepareBackend(
        "pg",
        {
          DATABASE_URL: "postgresql://u@aether/calliope",
          STELLAR_DB_AUTH: "svid",
        },
        { source: () => Promise.resolve(identity) },
      ),
    ).rejects.toThrow(/sslmode/);
  });

  it("svid: a missing DATABASE_URL still refuses by name", async () => {
    await expect(
      prepareBackend("pg", { STELLAR_DB_AUTH: "svid" }),
    ).rejects.toThrow(/DATABASE_URL/);
  });

  it("a non-pg backend asks nothing of the login", async () => {
    let opened = 0;
    const backend = await prepareBackend(
      "fixture",
      { STELLAR_DB_AUTH: "bogus" },
      {
        source: () => {
          opened++;
          return Promise.resolve(identity);
        },
      },
    );
    expect(backend.containers).toBeDefined();
    expect(opened).toBe(0);
  });
});
