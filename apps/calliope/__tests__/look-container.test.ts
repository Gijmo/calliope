import { describe, expect, it } from "vitest";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { InMemoryTransport } from "@modelcontextprotocol/sdk/inMemory.js";
import { FixtureBlobStore } from "../src/blob-store.js";
import { FixtureChaosDial } from "../src/chaos-client.js";
import { readContainer } from "../src/container-read.js";
import { writeContainer } from "../src/container-write.js";
import { FocusRegister } from "../src/focus-register.js";
import { createServer } from "../src/mcp/server.js";
import { createNote } from "../src/mcp/tools.js";
import { FixtureTagStore } from "../src/tag-store.js";
import type { BodyPointer } from "../src/types.js";

const TEXT = "hello world, from the tree";

async function rig() {
  const dial = new FixtureChaosDial();
  const blobs = new FixtureBlobStore();
  const tags = new FixtureTagStore();
  const created = await createNote(dial, "notes", { title: "Looked" }, tags);
  const note = (created as { node_id: string }).node_id;
  const facet = { blobs, dial };
  await writeContainer(
    facet,
    note,
    [{ op: "add", text: TEXT, position: "a0" }],
    "notes",
  );
  const slot = (await readContainer(facet, note)).blocks[0]?.slot ?? "";
  const focus = new FocusRegister();
  const server = createServer({
    chaos: { dial, scope: "notes" },
    containers: facet,
    tags,
    focus,
  });
  const [ct, st] = InMemoryTransport.createLinkedPair();
  const mcp = new Client({ name: "test", version: "0" });
  await Promise.all([server.connect(st), mcp.connect(ct)]);
  return { mcp, focus, note, slot };
}

const pointer = (node: string, section: string): BodyPointer => ({
  kind: "body",
  node,
  section,
  offsetFrom: 0,
  offsetTo: 5,
  text: "hello",
  ts: "2026-12-03T00:00:00Z",
});

describe("look resolves pointers through the container tree", () => {
  it("answers drift none for a live slot and gone for an unknown one", async () => {
    const { mcp, focus, note, slot } = await rig();
    expect(slot).not.toBe("");
    focus.set(pointer(note, slot), "2026-12-03T00:00:01Z");
    focus.pin(
      "gone-pin",
      pointer(note, "0".repeat(64)),
      "2026-12-03T00:00:02Z",
    );
    const res = await mcp.callTool({ name: "look", arguments: {} });
    expect(res.isError).toBeFalsy();
    const out = res.structuredContent as {
      focus: { drift: string };
      pins: { pin_id: string; drift: string }[];
    };
    expect(out.focus.drift).toBe("none");
    expect(out.pins).toEqual([
      expect.objectContaining({ pin_id: "gone-pin", drift: "gone" }),
    ]);
  });
});
