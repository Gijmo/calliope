/** Archived notes carry no inline tags. */
import { describe, expect, it } from "vitest";
import { FixtureChaosDial, opAdd, opCreate } from "../src/chaos-client.js";
import { MemoryBodies } from "./helpers/memory-bodies.js";
import { isArchived, maybeReconcileInlineTags } from "../src/mcp/tools.js";
import { FixtureTagStore } from "../src/tag-store.js";

const SCOPE = "notes";

async function mintNote(
  dial: FixtureChaosDial,
  label: string,
  archived: boolean,
): Promise<string> {
  const ops = [
    opCreate("Note", label),
    opAdd(label, "hasType", { toLiteral: "Note" }),
    ...(archived ? [opAdd(label, "isArchived", { toLiteral: "true" })] : []),
  ];
  const res = await dial.admit(ops, SCOPE);
  const token = res.minted[0] ?? "";
  expect(token).not.toBe("");
  return token;
}

describe("the inline-tag hook skips an archived note", () => {
  it("writes nothing for an archived body; a live body still reconciles", async () => {
    const dial = new FixtureChaosDial();
    const store = new FixtureTagStore();
    const client = new MemoryBodies();
    const archived = await mintNote(
      dial,
      "F:\\OneDrive :: unchroot.c.txt",
      true,
    );
    const live = await mintNote(dial, "Brain Soup/Idea.md", false);
    await client.saveBody(archived, [
      { text: "#include <stdio.h>\n#ifdef X\n#endif" },
    ]);
    await client.saveBody(live, [{ text: "prose #brain-soup" }]);

    await maybeReconcileInlineTags(client, dial, SCOPE, store, archived);
    await maybeReconcileInlineTags(client, dial, SCOPE, store, live);

    expect(await store.byNode(archived)).toEqual([]);
    expect(
      (await dial.edges(archived)).filter((e) => e.predicate === "hasTag"),
    ).toEqual([]);
    expect((await store.byNode(live)).map((r) => r.tag)).toEqual([
      "#brain-soup",
    ]);
  });

  it("isArchived reads the literal, not a node-valued edge or another value", () => {
    expect(
      isArchived([{ predicate: "isArchived", value: "true", isNode: false }]),
    ).toBe(true);
    expect(
      isArchived([{ predicate: "isArchived", value: "false", isNode: false }]),
    ).toBe(false);
    expect(
      isArchived([{ predicate: "isArchived", value: "true", isNode: true }]),
    ).toBe(false);
    expect(
      isArchived([{ predicate: "published", value: "true", isNode: false }]),
    ).toBe(false);
    expect(isArchived([])).toBe(false);
  });
});
