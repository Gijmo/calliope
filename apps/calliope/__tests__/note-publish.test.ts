/** Stream of Consciousness pass 4 (specs 048 + 049) — the write verbs publish. */
import { describe, expect, it, vi } from "vitest";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { InMemoryTransport } from "@modelcontextprotocol/sdk/inMemory.js";
import { FixtureBlobStore } from "../src/blob-store.js";
import { FixtureChaosDial } from "../src/chaos-client.js";
import type {
  NoteProjection,
  NotePublisher,
} from "../src/mcp/consciousness-emit.js";
import { createServer } from "../src/mcp/server.js";
import { FixtureTagStore } from "../src/tag-store.js";
import { fillOps } from "./helpers/born-block.js";

class RecordingPublisher implements NotePublisher {
  published: NoteProjection[] = [];
  retracted: string[] = [];
  refuse = false;
  publish(projection: NoteProjection): Promise<boolean> {
    if (this.refuse) return Promise.resolve(false);
    this.published.push(projection);
    return Promise.resolve(true);
  }
  retract(node: string): Promise<boolean> {
    if (this.refuse) return Promise.resolve(false);
    this.retracted.push(node);
    return Promise.resolve(true);
  }
}

async function rig(): Promise<{ mcp: Client; publisher: RecordingPublisher }> {
  const dial = new FixtureChaosDial();
  const blobs = new FixtureBlobStore();
  const publisher = new RecordingPublisher();
  const server = createServer({
    chaos: { dial, scope: "notes" },
    containers: { blobs, dial },
    tags: new FixtureTagStore(),
    consciousness: publisher,
  });
  const [ct, st] = InMemoryTransport.createLinkedPair();
  const mcp = new Client({ name: "test", version: "0" });
  await Promise.all([server.connect(st), mcp.connect(ct)]);
  return { mcp, publisher };
}

async function dissolve(mcp: Client): Promise<string> {
  const result = await mcp.callTool({
    name: "dissolve_note",
    arguments: {
      source_path: "Brain Soup/Idea.md",
      blocks: [{ text: "# Idea" }, { text: "first thought #alpha" }],
      title: "Idea",
      schema_type: "Note",
      mtime: "2026-09-04T00:00:00Z",
      ctime: "2026-09-01T00:00:00Z",
    },
  });
  expect(result.isError).toBeFalsy();
  return (result.structuredContent as { node_id: string }).node_id;
}

describe("the write verbs publish the note (pass 4)", () => {
  it("a dissolve publishes the note with its parts, tags and lifecycle", async () => {
    const { mcp, publisher } = await rig();
    const node = await dissolve(mcp);
    expect(publisher.published).toHaveLength(1);
    const p = publisher.published[0];
    expect(p?.node).toBe(node);
    expect(p?.body).toBe("# Idea\n\nfirst thought #alpha");
    expect(p?.title).toBe("Idea");
    expect(p?.sourcePath).toBe("Brain Soup/Idea.md");
    expect(p?.schemaType).toBe("Note");
    expect(p?.tags).toEqual(["#alpha"]);
    expect(p?.createdAt).toBe("2026-08-31T20:00:00-04:00");
    expect(p?.updatedAt).toBe("2026-09-03T20:00:00-04:00");
    expect(p?.lifecycle).toBe("active");
    expect(p?.authorKind).toBe("human");
    expect(p?.revision).toBeGreaterThanOrEqual(1);
  });

  it("a container write republishes; a write that nets out does not", async () => {
    const { mcp, publisher } = await rig();
    const node = await dissolve(mcp);
    const read = await mcp.callTool({
      name: "read_container",
      arguments: { container: node },
    });
    const { blocks } = read.structuredContent as {
      blocks: {
        slot: string;
        position: string;
        blobId: string;
        text: string;
      }[];
    };
    const last = blocks.at(-1);
    expect(last).toBeDefined();
    if (last === undefined) return;

    const changed = await mcp.callTool({
      name: "write_container",
      arguments: {
        container: node,
        ops: [
          {
            op: "update",
            slot: last.slot,
            oldBlobId: last.blobId,
            text: "second thought",
          },
        ],
      },
    });
    expect(changed.isError).toBeFalsy();
    expect(publisher.published).toHaveLength(2);
    expect(publisher.published[1]?.body).toBe("# Idea\n\nsecond thought");
    expect(publisher.published[1]?.authorKind).toBeUndefined();

    const reread = await mcp.callTool({
      name: "read_container",
      arguments: { container: node },
    });
    const current = (
      reread.structuredContent as { blocks: { slot: string; blobId: string }[] }
    ).blocks.at(-1);
    expect(current).toBeDefined();
    if (current === undefined) return;
    const noop = await mcp.callTool({
      name: "write_container",
      arguments: {
        container: node,
        ops: [
          {
            op: "update",
            slot: current.slot,
            oldBlobId: current.blobId,
            text: "second thought",
          },
        ],
      },
    });
    expect((noop.structuredContent as { noop: boolean }).noop).toBe(true);
    expect(publisher.published).toHaveLength(2);
  });

  it("a note minted by create_note publishes its title from hasName", async () => {
    const { mcp, publisher } = await rig();
    const minted = await mcp.callTool({
      name: "create_note",
      arguments: { title: "memory:feedback_probe" },
    });
    expect(minted.isError).toBeFalsy();
    const node = (minted.structuredContent as { node_id: string }).node_id;
    expect(publisher.published).toHaveLength(0);
    const written = await mcp.callTool({
      name: "write_container",
      arguments: {
        container: node,
        ops: await fillOps(mcp, node, "the memory's prose"),
      },
    });
    expect(written.isError).toBeFalsy();
    expect(publisher.published).toHaveLength(1);
    expect(publisher.published[0]?.title).toBe("memory:feedback_probe");
    expect(publisher.published[0]?.body).toBe("the memory's prose");
  });

  it("a refusing publisher never fails the write", async () => {
    const { mcp, publisher } = await rig();
    publisher.refuse = true;
    const node = await dissolve(mcp);
    expect(node).toMatch(/^[0-9a-f]{64}$/);
    expect(publisher.published).toHaveLength(0);
  });

  it("without a publisher the verbs behave exactly as before", async () => {
    const dial = new FixtureChaosDial();
    const server = createServer({
      chaos: { dial, scope: "notes" },
      containers: { blobs: new FixtureBlobStore(), dial },
      tags: new FixtureTagStore(),
    });
    const [ct, st] = InMemoryTransport.createLinkedPair();
    const mcp = new Client({ name: "test", version: "0" });
    await Promise.all([server.connect(st), mcp.connect(ct)]);
    const node = await dissolve(mcp);
    expect(node).toMatch(/^[0-9a-f]{64}$/);
  });
});

describe("the delete verbs keep the index in step (eros)", () => {
  async function call(
    mcp: Client,
    name: string,
    args: Record<string, unknown>,
  ): Promise<Record<string, unknown>> {
    const result = await mcp.callTool({ name, arguments: args });
    expect(result.isError).toBeFalsy();
    return result.structuredContent as Record<string, unknown>;
  }

  it("suppress retracts the note; a dry run retracts nothing", async () => {
    const { mcp, publisher } = await rig();
    const node = await dissolve(mcp);
    await call(mcp, "delete_note", { ids: [node] });
    expect(publisher.retracted).toEqual([]);
    await call(mcp, "delete_note", { ids: [node], dry_run: false });
    expect(publisher.retracted).toEqual([node]);
    expect(publisher.published).toHaveLength(1);
  });

  it("an already-suppressed note is retracted again (heals a stale row)", async () => {
    const { mcp, publisher } = await rig();
    const node = await dissolve(mcp);
    await call(mcp, "delete_note", { ids: [node], dry_run: false });
    const again = await call(mcp, "delete_note", {
      ids: [node],
      dry_run: false,
    });
    expect((again.notes as { status: string }[]).map((n) => n.status)).toEqual([
      "already_suppressed",
    ]);
    expect(publisher.retracted).toEqual([node, node]);
  });

  it("restore publishes the note back, with its body", async () => {
    const { mcp, publisher } = await rig();
    const node = await dissolve(mcp);
    await call(mcp, "delete_note", { ids: [node], dry_run: false });
    await call(mcp, "restore_note", { ids: [node] });
    expect(publisher.published).toHaveLength(2);
    expect(publisher.published[1]?.node).toBe(node);
    expect(publisher.published[1]?.body).toBe("# Idea\n\nfirst thought #alpha");
    await call(mcp, "restore_note", { ids: [node] });
    expect(publisher.published).toHaveLength(2);
  });

  it("purge retracts the note; a dry purge retracts nothing", async () => {
    const { mcp, publisher } = await rig();
    const node = await dissolve(mcp);
    await call(mcp, "delete_note", { ids: [node], purge: true });
    expect(publisher.retracted).toEqual([]);
    await call(mcp, "delete_note", {
      ids: [node],
      purge: true,
      dry_run: false,
    });
    expect(publisher.retracted).toEqual([node]);
    await call(mcp, "delete_note", {
      ids: [node],
      purge: true,
      dry_run: false,
    });
    expect(publisher.retracted).toEqual([node, node]);
  });

  it("a write to a suppressed note retracts instead of publishing", async () => {
    const { mcp, publisher } = await rig();
    const node = await dissolve(mcp);
    await call(mcp, "delete_note", { ids: [node], dry_run: false });
    const written = await call(mcp, "write_container", {
      container: node,
      ops: [{ op: "add", text: "a later thought", position: "z0" }],
    });
    expect(written.noop).toBe(false);
    expect(publisher.published).toHaveLength(1);
    expect(publisher.retracted).toEqual([node, node]);
  });

  it("dry runs retract nothing, whatever the ids' status", async () => {
    const { mcp, publisher } = await rig();
    const node = await dissolve(mcp);
    const ghost = "cd".repeat(32);
    await call(mcp, "delete_note", { ids: [node], dry_run: false });
    expect(publisher.retracted).toEqual([node]);
    await call(mcp, "delete_note", { ids: [node, ghost] });
    await call(mcp, "delete_note", { ids: [ghost], purge: true });
    expect(publisher.retracted).toEqual([node]);
  });

  it("an id with no facts is retracted on a real suppress (heals a stale row)", async () => {
    const { mcp, publisher } = await rig();
    const ghost = "cd".repeat(32);
    const out = await call(mcp, "delete_note", {
      ids: [ghost],
      dry_run: false,
    });
    expect((out.notes as { status: string }[])[0]?.status).toBe("not_found");
    expect(publisher.retracted).toEqual([ghost]);
  });

  it("restore without a container facet publishes nothing and logs nothing", async () => {
    const dial = new FixtureChaosDial();
    const publisher = new RecordingPublisher();
    const server = createServer({
      chaos: { dial, scope: "notes" },
      tags: new FixtureTagStore(),
      consciousness: publisher,
    });
    const [ct, st] = InMemoryTransport.createLinkedPair();
    const mcp = new Client({ name: "test", version: "0" });
    await Promise.all([server.connect(st), mcp.connect(ct)]);
    const node = (await call(mcp, "create_note", { title: "facetless" }))
      .node_id as string;
    const stderr = vi
      .spyOn(process.stderr, "write")
      .mockImplementation(() => true);
    try {
      await call(mcp, "delete_note", { ids: [node], dry_run: false });
      const restored = await call(mcp, "restore_note", { ids: [node] });
      expect((restored.totals as { restored: number }).restored).toBe(1);
      expect(publisher.retracted).toEqual([node]);
      expect(publisher.published).toEqual([]);
      expect(stderr).not.toHaveBeenCalled();
    } finally {
      stderr.mockRestore();
    }
  });

  it("without a publisher the delete verbs still answer", async () => {
    const dial = new FixtureChaosDial();
    const server = createServer({
      chaos: { dial, scope: "notes" },
      containers: { blobs: new FixtureBlobStore(), dial },
      tags: new FixtureTagStore(),
    });
    const [ct, st] = InMemoryTransport.createLinkedPair();
    const mcp = new Client({ name: "test", version: "0" });
    await Promise.all([server.connect(st), mcp.connect(ct)]);
    const node = await dissolve(mcp);
    await call(mcp, "delete_note", { ids: [node], dry_run: false });
    const restored = await call(mcp, "restore_note", { ids: [node] });
    expect((restored.totals as { restored: number }).restored).toBe(1);
  });
});
