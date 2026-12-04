import { describe, expect, it } from "vitest";
import { MemoryBodies } from "./helpers/memory-bodies.js";
import { FixtureChaosDial, opAdd } from "../src/chaos-client.js";
import { FixtureTagStore } from "../src/tag-store.js";
import {
  dissolveContainer,
  reconcileAttrs,
  sinkNoteVersion,
  NotesSinkError,
} from "../src/notes-sink.js";
import type { ChaosDial, ChaosOp, PlacedEdge } from "../src/chaos-client.js";
import { sha256 } from "../src/document-store.js";

const SCOPE = "notes";

function rig() {
  return {
    client: new MemoryBodies(),
    dial: new FixtureChaosDial(),
    tags: new FixtureTagStore(),
  };
}

describe("sinkNoteVersion (F6)", () => {
  it("mints a note keyed by source_path with a one-block body and provenance attrs", async () => {
    const { client, dial, tags } = rig();
    const res = await sinkNoteVersion(client, dial, SCOPE, tags, {
      source_path: "Brain Soup/Idea.md",
      body_text: "# Idea\n\nprose #brain-soup",
      subject: "Idea",
      schema_type: "DigitalDocument",
      source_kind: "vault-note",
      mtime: "2026-07-01T00:00:00Z",
    });
    expect(res.created).toBe(true);
    expect(res.generation).toBe("minted");

    const body = await client.readBody(res.node_id);
    expect(body).toHaveLength(1);
    expect(body[0]?.text).toBe("# Idea\n\nprose #brain-soup");

    expect(await dial.findByName("Note", "Brain Soup/Idea.md")).toEqual([
      res.node_id,
    ]);

    const edges = await dial.edges(res.node_id);
    const attr = (p: string) =>
      edges.find((e) => e.predicate === p && !e.isNode)?.value;
    expect(attr("source_path")).toBe("Brain Soup/Idea.md");
    expect(attr("raw_hash")).toBe(sha256("# Idea\n\nprose #brain-soup"));
    expect(attr("source_kind")).toBe("vault-note");
    expect(attr("mtime")).toBe("2026-06-30T20:00:00-04:00");
    expect(attr("title")).toBe("Idea");
    expect(attr("schema_type")).toBe("DigitalDocument");
    expect(attr("ctime")).toBeUndefined();
    expect(attr("file_path")).toBeUndefined();

    expect(attr("hasTag")).toBe("#brain-soup");
  });

  it("a new version supersedes as a CoW generation; identical body no-ops", async () => {
    const { client, dial, tags } = rig();
    const v1 = await sinkNoteVersion(client, dial, SCOPE, tags, {
      source_path: "Notes/n.md",
      body_text: "v1",
    });
    const v2 = await sinkNoteVersion(client, dial, SCOPE, tags, {
      source_path: "Notes/n.md",
      body_text: "v2",
    });
    expect(v2.node_id).toBe(v1.node_id);
    expect(v2.created).toBe(false);
    expect(v2.generation).toBe("superseded");
    const revs = await client.readRevisions(v1.node_id);
    expect(revs).toHaveLength(2);
    const [newest, oldest] = revs;
    if (!newest || !oldest) throw new Error("missing revisions");
    expect(
      (await client.readRevisionAt(v1.node_id, oldest.revision)).map(
        (s) => s.text,
      ),
    ).toEqual(["v1"]);
    expect(
      (await client.readRevisionAt(v1.node_id, newest.revision)).map(
        (s) => s.text,
      ),
    ).toEqual(["v2"]);
    const hashes = (await dial.edges(v1.node_id)).filter(
      (e) => e.predicate === "raw_hash",
    );
    expect(hashes).toHaveLength(1);
    expect(hashes[0]?.value).toBe(sha256("v2"));

    const eventsBefore = (await client.readRevisions(v1.node_id)).length;
    const admitsBefore = dial.admits.length;
    const v3 = await sinkNoteVersion(client, dial, SCOPE, tags, {
      source_path: "Notes/n.md",
      body_text: "v2",
    });
    expect(v3.generation).toBe("nooped");
    expect((await client.readRevisions(v1.node_id)).length).toBe(eventsBefore);
    expect(dial.admits.length).toBe(admitsBefore);
  });

  it("a refused admit surfaces as a NotesSinkError with violations", async () => {
    const { client, dial, tags } = rig();
    dial.refuseWith = [{ rule: "nope" }];
    await expect(
      sinkNoteVersion(client, dial, SCOPE, tags, {
        source_path: "Notes/refused.md",
        body_text: "x",
      }),
    ).rejects.toThrow(NotesSinkError);
  });

  it("a suppressed note's path refuses suppressed_exists; the hidden body is untouched", async () => {
    const { client, dial, tags } = rig();
    const v1 = await sinkNoteVersion(client, dial, SCOPE, tags, {
      source_path: "Notes/hidden.md",
      body_text: "v1",
    });
    await dial.admit(
      [opAdd(v1.node_id, "suppressed", { toLiteral: "true" })],
      SCOPE,
    );
    await expect(
      sinkNoteVersion(client, dial, SCOPE, tags, {
        source_path: "Notes/hidden.md",
        body_text: "v2",
      }),
    ).rejects.toThrow(/suppressed_exists/);
    expect((await client.readBody(v1.node_id))[0]?.text).toBe("v1");
  });

  it("dissolveContainer promotes a multi-block container with tags + provenance (F9)", async () => {
    const { client, dial, tags } = rig();
    const res = await dissolveContainer(client, dial, SCOPE, tags, {
      source_path: "Notes/multi.md",
      blocks: ["# Multi", "first para #f9", "second para"],
      title: "Multi",
      mtime: "2026-08-01T00:00:00Z",
    });
    expect(res.created).toBe(true);
    expect(res.generation).toBe("minted");
    const body = await client.readBody(res.node_id);
    expect(body.map((s) => s.text)).toEqual([
      "# Multi",
      "first para #f9",
      "second para",
    ]);
    const edges = await dial.edges(res.node_id);
    const attr = (p: string) =>
      edges.find((e) => e.predicate === p && !e.isNode)?.value;
    expect(attr("source_path")).toBe("Notes/multi.md");
    expect(attr("title")).toBe("Multi");
    expect(attr("hasTag")).toBe("#f9");

    const admits = dial.admits.length;
    const again = await dissolveContainer(client, dial, SCOPE, tags, {
      source_path: "Notes/multi.md",
      blocks: ["# Multi", "first para #f9", "second para"],
      title: "Multi",
      mtime: "2026-08-01T00:00:00Z",
    });
    expect(again.generation).toBe("nooped");
    expect(dial.admits.length).toBe(admits);

    const v2 = await dissolveContainer(client, dial, SCOPE, tags, {
      source_path: "Notes/multi.md",
      blocks: ["# Multi", "rewritten"],
      title: "Multi",
    });
    expect(v2.generation).toBe("superseded");
    const revs = await client.readRevisions(res.node_id);
    expect(revs).toHaveLength(2);
    const oldest = revs.at(-1);
    if (!oldest) throw new Error("missing revision");
    expect(
      (await client.readRevisionAt(res.node_id, oldest.revision)).map(
        (s) => s.text,
      ),
    ).toEqual(["# Multi", "first para #f9", "second para"]);
  });

  it("title collisions cannot collapse identities — paths are the key", async () => {
    const { client, dial, tags } = rig();
    const a = await sinkNoteVersion(client, dial, SCOPE, tags, {
      source_path: "A/Untitled.md",
      body_text: "a",
      subject: "Untitled",
    });
    const b = await sinkNoteVersion(client, dial, SCOPE, tags, {
      source_path: "B/Untitled.md",
      body_text: "b",
      subject: "Untitled",
    });
    expect(a.node_id).not.toBe(b.node_id);
  });
});

describe("reconcileAttrs converges to exactly {want} (aiws:converge R-E3)", () => {
  it("retracts a stale sibling beside want, in its own form, and keeps want", async () => {
    const { client, dial, tags } = rig();
    const v1 = await sinkNoteVersion(client, dial, SCOPE, tags, {
      source_path: "Notes/split.md",
      body_text: "v1",
      subject: "Split",
    });
    await dial.admit(
      [
        opAdd(v1.node_id, "title", { toLiteral: "Stale" }),
        opAdd(v1.node_id, "title", { toNode: v1.node_id }),
      ],
      SCOPE,
    );
    const before = dial.admits.length;
    await sinkNoteVersion(client, dial, SCOPE, tags, {
      source_path: "Notes/split.md",
      body_text: "v1",
      subject: "Split",
    });
    const titles = (await dial.edges(v1.node_id)).filter(
      (e) => e.predicate === "title",
    );
    expect(titles).toEqual([
      expect.objectContaining({ value: "Split", isNode: false }),
    ]);
    const batch = dial.admits
      .slice(before)
      .flatMap((a) => a.ops)
      .filter((op) => op.predicate === "title");
    expect(batch.map((op) => op.op).sort()).toEqual([
      "removeEdge",
      "removeEdge",
    ]);
  });
});

describe("reconcileAttrs over placed reads", () => {
  const N = "a".repeat(64);
  const G1 = "1".repeat(64);
  const G2 = "2".repeat(64);
  const placed = (
    value: string,
    graph: string,
    isNode = false,
  ): PlacedEdge => ({
    subject: N,
    predicate: "title",
    value,
    isNode,
    domain: isNode ? "node" : "scalar",
    graph,
  });
  function stub(read: {
    placed?: PlacedEdge[];
    edges?: { predicate: string; value: string; isNode: boolean }[];
  }) {
    const sent: ChaosOp[][] = [];
    const dial = {
      admit: (ops: ChaosOp[]) => {
        sent.push(ops);
        return Promise.resolve({ admitted: true, minted: [], violations: [] });
      },
      edges: () => Promise.resolve(read.edges ?? []),
      ...(read.placed !== undefined
        ? { placedEdges: () => Promise.resolve(read.placed ?? []) }
        : {}),
    } as unknown as ChaosDial;
    return { dial, sent };
  }

  it("keeps one want, retracts every other value pinned to its own scope", async () => {
    const { dial, sent } = stub({
      placed: [
        placed("Want", G1),
        placed("Want", G2),
        placed("Stale", ""),
        placed(N, G1, true),
      ],
    });
    await reconcileAttrs(dial, SCOPE, N, new Map([["title", "Want"]]));
    expect(sent).toHaveLength(1);
    expect(sent[0]).toEqual([
      expect.objectContaining({
        op: "removeEdge",
        to_literal: "Want",
        graph: G2,
      }),
      expect.objectContaining({ op: "removeEdge", to_literal: "Stale" }),
      expect.objectContaining({ op: "removeEdge", to_node: N, graph: G1 }),
    ]);
    expect(sent[0]?.[1]).not.toHaveProperty("graph");
  });

  it("an exact {want} sends nothing; a dial with no placed read falls back to edges", async () => {
    const exact = stub({ placed: [placed("Want", G1)] });
    await reconcileAttrs(exact.dial, SCOPE, N, new Map([["title", "Want"]]));
    expect(exact.sent).toHaveLength(0);
    const bare = stub({
      edges: [{ predicate: "title", value: "Stale", isNode: false }],
    });
    await reconcileAttrs(bare.dial, SCOPE, N, new Map([["title", "Want"]]));
    expect(bare.sent[0]).toEqual([
      expect.objectContaining({ op: "removeEdge", to_literal: "Stale" }),
      expect.objectContaining({ op: "addEdge", to_literal: "Want" }),
    ]);
  });
});
