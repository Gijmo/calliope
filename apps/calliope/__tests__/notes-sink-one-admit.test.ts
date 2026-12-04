import { describe, expect, it } from "vitest";
import { MemoryBodies } from "./helpers/memory-bodies.js";
import { FixtureChaosDial, opAdd } from "../src/chaos-client.js";
import { FixtureTagStore } from "../src/tag-store.js";
import { sinkNoteVersion } from "../src/notes-sink.js";
import { createNote, isCreateNoteError } from "../src/mcp/tools.js";

const SCOPE = "notes";

describe("createNote carries attrs on the mint", () => {
  it("a new note is born whole: attrs ride the createNode batch", async () => {
    const dial = new FixtureChaosDial();
    const res = await createNote(dial, SCOPE, {
      title: "Born/Whole.md",
      attrs: new Map([["source_path", "Born/Whole.md"]]),
    });
    if (isCreateNoteError(res)) throw new Error(res.detail);
    expect(res.created).toBe(true);
    const mints = dial.admits.filter((a) =>
      a.ops.some((o) => o.op === "createNode" && o.label === "Born/Whole.md"),
    );
    expect(mints).toHaveLength(1);
    const attr = (await dial.edges(res.node_id)).find(
      (e) => e.predicate === "source_path",
    );
    expect(attr?.value).toBe("Born/Whole.md");
    expect(
      mints[0]?.ops.some(
        (o) => o.op === "addEdge" && o.predicate === "source_path",
      ),
    ).toBe(true);
  });
});

describe("sinkNoteVersion admits (one logical write)", () => {
  it("a new note lands in ONE graph admit (mint + provenance + additive)", async () => {
    const client = new MemoryBodies();
    const dial = new FixtureChaosDial();
    const tags = new FixtureTagStore();
    await sinkNoteVersion(
      client,
      dial,
      SCOPE,
      tags,
      { source_path: "One/Admit.md", body_text: "plain prose" },
      undefined,
      { additiveAttrs: [["document_id", "doc-1"]] },
    );
    const noteAdmits = dial.admits.filter((a) =>
      a.ops.some((o) => o.op === "addEdge" && o.from_id === "One/Admit.md"),
    );
    expect(noteAdmits).toHaveLength(1);
    expect(dial.admits.at(-1)).toBe(noteAdmits[0]);
  });

  it("an existing note's reconcile + additive assert are ONE admit", async () => {
    const client = new MemoryBodies();
    const dial = new FixtureChaosDial();
    const tags = new FixtureTagStore();
    const first = await sinkNoteVersion(client, dial, SCOPE, tags, {
      source_path: "One/Again.md",
      body_text: "v1",
    });
    const before = dial.admits.length;
    await sinkNoteVersion(
      client,
      dial,
      SCOPE,
      tags,
      { source_path: "One/Again.md", body_text: "v2" },
      undefined,
      { additiveAttrs: [["document_id", "doc-2"]] },
    );
    expect(dial.admits.length - before).toBe(1);
    const edges = await dial.edges(first.node_id);
    expect(edges.find((e) => e.predicate === "raw_hash")?.value).not.toBe(
      undefined,
    );
    expect(
      edges.some((e) => e.predicate === "document_id" && e.value === "doc-2"),
    ).toBe(true);
  });
});

describe("createNote attrOps (what the mint sent)", () => {
  it("is the mint batch's attribute ops on a mint and empty on reuse", async () => {
    const dial = new FixtureChaosDial();
    const attrs = new Map([["k", "v"]]);
    const first = await createNote(dial, SCOPE, { title: "T/1", attrs });
    if (isCreateNoteError(first)) throw new Error(first.detail);
    expect(first.attrOps).toEqual([opAdd("T/1", "k", { toLiteral: "v" })]);
    const again = await createNote(dial, SCOPE, { title: "T/1", attrs });
    if (isCreateNoteError(again)) throw new Error(again.detail);
    expect(again.created).toBe(false);
    expect(again.attrOps).toEqual([]);
  });
});
